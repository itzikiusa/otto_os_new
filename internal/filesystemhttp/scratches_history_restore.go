package filesystemhttp

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/fsio"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/sandbox"
)

var scratchRestoreSchema = httpjson.Schema{Name: "IdeHistoryRestoreReq", Fields: []httpjson.Field{
	{Name: "root", Kind: httpjson.String, Default: true},
	{Name: "target", Kind: httpjson.Struct, Schema: &ideTargetFields, Nullable: true},
	{Name: "id", Kind: httpjson.String, Required: true},
}}

type scratchRestoreResponse struct {
	OK        bool   `json:"ok"`
	Path      string `json:"path"`
	Content   string `json:"content"`
	Recreated bool   `json:"recreated"`
}

func (h *handler) serveScratchRestore(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	fields, ok := httpjson.Decode(w, r, scratchRestoreSchema)
	if !ok {
		return
	}
	var target struct {
		Root string `json:"root"`
		Kind string `json:"kind"`
	}
	if raw := fields["target"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &target); err != nil {
			problem(w, r, invalid("invalid Local History restore target"))
			return
		}
	}
	if target.Kind == "ssh" {
		problem(w, r, invalid("local history requires a local target"))
		return
	}
	root := strings.TrimSpace(target.Root)
	if field := httpjson.StringField(fields, "root"); field != nil && strings.TrimSpace(*field) != "" {
		root = strings.TrimSpace(*field)
	}
	if root == "" {
		problem(w, r, invalid("missing 'root' parameter"))
		return
	}
	id := *httpjson.StringField(fields, "id")
	resp, err := filesystemWork(r.Context(), ideWriteSlots, 10*time.Second, func(ctx context.Context) (any, error) {
		return h.restoreScratchHistory(ctx, actor.EffectiveUser, root, id)
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, resp)
}

func (h *handler) restoreScratchHistory(ctx context.Context, user identity.User, rawRoot, id string) (scratchRestoreResponse, error) {
	var out scratchRestoreResponse
	project, err := h.openIDEProject(ctx, user, rawRoot, true)
	if err != nil {
		return out, err
	}
	defer project.dir.Close()
	s := h.o.Scratches
	checkScratchAccess := s.rootAccess(user)
	inside, allowed := checkScratchAccess(project.path)
	if !allowed {
		return out, forbidden("Scratches belong to their owner")
	}
	if !inside {
		return out, core.Error{Kind: core.NotFound, Detail: "no such local IDE mutation route"}
	}
	bucket := s.openHistoryBucket(project.path)
	if bucket != nil {
		defer bucket.Close()
	}
	for _, row := range loadScratchHistoryRecords(bucket) {
		if row.ID != id {
			continue
		}
		full, err := historyPathAllowed(user, project, checkScratchAccess, row.Path)
		if err != nil {
			return out, err
		}
		if !user.IsRoot && sandbox.IsProjectControlPath(full) {
			return out, forbidden("only the root user can change git or agent control paths")
		}
		rel, err := filepath.Rel(project.path, full)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			return out, forbidden("restore target leaves the workspace")
		}
		body, ok := readScratchHistoryBlob(bucket, row.Digest)
		if !ok {
			return out, core.Error{Kind: core.NotFound, Detail: "local history blob for entry '" + id + "' was pruned or missing"}
		}
		return s.publishScratchRestore(ctx, project, rel, full, body)
	}
	return out, core.Error{Kind: core.NotFound, Detail: "local history entry '" + id + "' not found"}
}

func (s *Scratches) publishScratchRestore(ctx context.Context, project rootedIDEProject, rel, full string, body []byte) (scratchRestoreResponse, error) {
	var out scratchRestoreResponse
	lock, err := ideWrites.Lock(ctx, full)
	if err != nil {
		return out, checkCancel(ctx)
	}
	defer lock.Close()
	if err = checkCancel(ctx); err != nil {
		return out, err
	}
	dir, leaf := filepath.Dir(rel), filepath.Base(rel)
	parent, err := openRestoreDirectory(ctx, project.dir, dir)
	if err != nil {
		return out, err
	}
	defer parent.Close()
	before, err := parent.Lstat(leaf)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return out, filesystemError("stat restore file", full, err)
	}
	var prior []byte
	var havePrior bool
	if missing {
		tmp, _, err := prepareScratchBytes(parent, body, 0600)
		if err != nil {
			return out, filesystemError("prepare restore file", full, err)
		}
		defer parent.Remove(tmp)
		if err = checkCancel(ctx); err != nil {
			return out, err
		}
		if err = parent.Link(tmp, leaf); errors.Is(err, fs.ErrExist) {
			return out, ideSaveConflict(full)
		} else if err != nil {
			return out, filesystemError("publish restore file", full, err)
		}
	} else {
		if !before.Mode().IsRegular() {
			return out, forbidden("restore target is not a plain file")
		}
		prior, havePrior = scratchSnapshot(parent, leaf, before)
		if err = fsio.ReplaceRootFile(ctx, parent, leaf, string(body), before); errors.Is(err, fsio.ErrRootFileChanged) {
			return out, ideSaveConflict(full)
		} else if err != nil {
			if ctx.Err() != nil {
				return out, checkCancel(ctx)
			}
			return out, filesystemError("restore file", full, err)
		}
	}
	if havePrior {
		s.recordHistory(project.protected, project.path, full, prior, "external", "Before restore", true, 14)
	}
	s.recordHistory(project.protected, project.path, full, body, "restored", "Restored", false, 14)
	return scratchRestoreResponse{OK: true, Path: full, Content: string(body), Recreated: missing}, nil
}

// Keep each verified parent descriptor anchored as the next directory opens,
// including when a deleted file's parent directories must be recreated.
func openRestoreDirectory(ctx context.Context, project *os.Root, rel string) (*os.Root, error) {
	parent, err := project.OpenRoot(".")
	if err != nil {
		return nil, filesystemError("open restore root", rel, err)
	}
	if rel == "." {
		return parent, nil
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if err := checkCancel(ctx); err != nil {
			parent.Close()
			return nil, err
		}
		info, err := parent.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			if err = parent.Mkdir(part, 0777); err == nil || errors.Is(err, fs.ErrExist) {
				info, err = parent.Lstat(part)
			}
		}
		if err != nil {
			parent.Close()
			return nil, filesystemError("open restore directory", rel, err)
		}
		if !info.IsDir() {
			parent.Close()
			return nil, forbidden("restore directory must be a plain directory")
		}
		next, err := parent.OpenRoot(part)
		parent.Close()
		if err != nil {
			return nil, filesystemError("open restore directory", rel, err)
		}
		opened, err := next.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			next.Close()
			return nil, forbidden("restore directory changed before open")
		}
		parent = next
	}
	return parent, nil
}
