package filesystemhttp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/sandbox"
	"otto/internal/secretpaths"
	"otto/internal/serdejson"
)

var scratchMutationSchema = httpjson.Schema{Name: "IdeFsMutateReq", Fields: []httpjson.Field{
	{Name: "target", Kind: httpjson.Struct, Schema: &ideTargetFields, Required: true},
	{Name: "op", Kind: httpjson.Enum, Variants: []string{"mkdir", "create_file", "rename", "delete", "duplicate"}, Required: true},
	{Name: "path", Kind: httpjson.String, Required: true},
	{Name: "dest_path", Kind: httpjson.String, Nullable: true},
	{Name: "local_history_enabled", Aliases: []string{"record_local_history"}, Kind: httpjson.Bool},
	{Name: "local_history_retention_days", Kind: serdejson.Uint32, Nullable: true},
}}

func (h *handler) serveScratchMutation(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	fields, ok := httpjson.Decode(w, r, scratchMutationSchema)
	if !ok {
		return
	}
	var target struct {
		Kind         string `json:"kind"`
		Root         string `json:"root"`
		ConnectionID string `json:"connection_id"`
	}
	if err := json.Unmarshal(fields["target"], &target); err != nil {
		problem(w, r, invalid("invalid IDE file target"))
		return
	}
	op := *httpjson.StringField(fields, "op")
	if (target.Kind != "" && target.Kind != "local") || target.ConnectionID != "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such local IDE mutation route"})
		return
	}
	history := httpjson.BoolField(fields, "local_history_enabled")
	var days uint32
	if raw := fields["local_history_retention_days"]; len(raw) != 0 {
		_ = json.Unmarshal(raw, &days)
	}
	if days == 0 && (len(fields["local_history_retention_days"]) == 0 || string(fields["local_history_retention_days"]) == "null") {
		days = 14
	}
	path := *httpjson.StringField(fields, "path")
	value, err := filesystemWork(r.Context(), ideWriteSlots, 10*time.Second, func(ctx context.Context) (any, error) {
		full, err := h.mutateScratch(ctx, actor.EffectiveUser, target.Root, path, op, httpjson.StringField(fields, "dest_path"), history == nil || *history, int(min(365, max(1, days))))
		if err != nil {
			return nil, err
		}
		return struct {
			OK   bool   `json:"ok"`
			Path string `json:"path"`
		}{true, displayPath(full)}, nil
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, value)
}

func (h *handler) mutateScratch(ctx context.Context, user identity.User, root, raw, op string, destination *string, history bool, days int) (string, error) {
	target, err := h.ideLocalPath(root)
	if err != nil {
		return "", err
	}
	target, err = canonicalIDE(target)
	if err != nil {
		return "", filesystemError("resolve Scratches root", root, err)
	}
	s := h.o.Scratches
	inside, allowed := s.RootAccess(user, target)
	if !inside && op == "rename" {
		if destination == nil || strings.TrimSpace(*destination) == "" {
			return "", invalid("dest_path is required for rename")
		}
		return h.renameIDEFile(ctx, user, root, target, raw, *destination, history, days)
	}
	if !inside && (op == "create_file" || op == "mkdir") {
		return h.createIDEEntry(ctx, user, root, target, raw, op == "mkdir")
	}
	// Only the selected Scratch root authorizes its specialized operations.
	if !inside || (op != "create_file" && op != "delete") {
		return "", core.Error{Kind: core.NotFound, Detail: "no such local IDE mutation route"}
	}
	if !allowed {
		return "", forbidden("Scratches belong to their owner")
	}
	project, err := h.openIDEProject(ctx, user, root, true)
	if err != nil {
		return "", err
	}
	defer project.dir.Close()
	if project.path != target {
		return "", core.Error{Kind: core.Conflict, Detail: "Scratches root changed before mutation"}
	}
	path, err := h.ideLocalPath(raw)
	if err != nil {
		return "", err
	}
	if path == "" || path == "." {
		return "", invalid("invalid scratch mutation path")
	}
	if !filepath.IsAbs(path) {
		path = strings.TrimRight(project.path, "/") + "/" + path
	}
	parentPath, name := filepath.Split(strings.TrimRight(path, "/"))
	if name == "" || name == "." || name == ".." || path == project.path {
		return "", forbidden("cannot mutate the workspace root")
	}
	parentPath = strings.TrimRight(parentPath, "/")
	canonical, err := canonicalIDE(parentPath)
	if op == "create_file" && errors.Is(err, fs.ErrNotExist) {
		if prospective := secretpaths.CanonicalizeProspective(parentPath); prospective != nil {
			canonical, err = *prospective, nil
		}
	}
	if err != nil {
		return "", filesystemError("resolve scratch directory", parentPath, err)
	}
	rel, err := filepath.Rel(project.path, canonical)
	if err != nil || !filepath.IsLocal(rel) {
		return "", forbidden("scratch mutation path leaves the workspace")
	}
	full := filepath.Join(canonical, name)
	if _, allowed := s.RootAccess(user, full); !allowed {
		return "", forbidden("Scratches belong to their owner")
	}
	if !user.IsRoot && (project.protected.InProtectedDir(full) || project.protected.IsDeniedFile(full) || sandbox.IsProjectControlPath(full)) {
		return "", forbidden("scratch mutation targets a protected path")
	}
	lock, err := ideWrites.Lock(ctx, full)
	if err != nil {
		return "", checkCancel(ctx)
	}
	defer lock.Close()
	if err = checkCancel(ctx); err != nil {
		return "", err
	}
	if op == "create_file" {
		if err = project.dir.MkdirAll(rel, 0777); err != nil {
			return "", filesystemError("create scratch directory", canonical, err)
		}
	}
	parent, err := project.dir.OpenRoot(rel)
	if err != nil {
		return "", filesystemError("open scratch directory", canonical, err)
	}
	defer parent.Close()
	if op == "create_file" {
		content := newScratchFileContent(parent, name, canonical)
		tmp, _, err := prepareScratchBytes(parent, content, 0666)
		if err != nil {
			return "", filesystemError("write scratch file", full, err)
		}
		defer parent.Remove(tmp)
		if err = checkCancel(ctx); err != nil {
			return "", err
		}
		if err = parent.Link(tmp, name); errors.Is(err, fs.ErrExist) {
			return "", core.Error{Kind: core.Conflict, Detail: "'" + full + "' already exists"}
		} else if err != nil {
			return "", filesystemError("publish new scratch file", full, err)
		}
		if history {
			s.recordHistory(project.protected, project.path, full, content, "created", "Created", false, days)
		}
		return full, nil
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return "", filesystemError("stat scratch for delete", full, err)
	}
	if history {
		s.recordScratchDelete(ctx, project, parent, name, full, info, days)
	}
	if err = checkCancel(ctx); err != nil {
		return "", err
	}
	latest, err := parent.Lstat(name)
	if err != nil || !os.SameFile(info, latest) {
		return "", core.Error{Kind: core.Conflict, Detail: "scratch changed before delete"}
	}
	if info.IsDir() {
		err = parent.RemoveAll(name)
	} else {
		err = parent.Remove(name)
	}
	if err != nil {
		return "", filesystemError("delete scratch file", full, err)
	}
	return full, nil
}

func newScratchFileContent(dir *os.Root, name, parent string) []byte {
	if !strings.EqualFold(filepath.Ext(name), ".go") {
		return nil
	}
	if f, err := dir.Open("."); err == nil {
		entries, _ := f.ReadDir(16)
		f.Close()
		for _, entry := range entries {
			leaf := entry.Name()
			if leaf == name || filepath.Ext(leaf) != ".go" || strings.HasSuffix(leaf, "_test.go") || !entry.Type().IsRegular() {
				continue
			}
			if pkg := scratchSiblingPackage(dir, leaf); pkg != "" {
				return []byte("package " + pkg + "\n\n")
			}
		}
	}
	dirName := filepath.Base(parent)
	info, err := dir.Stat("go.mod")
	switch dirName {
	case "cmd", "main", "server", "cli":
		return []byte("package main\n\n")
	}
	if err == nil && info.Mode().IsRegular() {
		return []byte("package main\n\n")
	}
	pkg := strings.Map(func(ch rune) rune {
		if 'a' <= ch && ch <= 'z' || '0' <= ch && ch <= '9' || ch == '_' {
			return ch
		}
		if 'A' <= ch && ch <= 'Z' {
			return ch + 'a' - 'A'
		}
		return -1
	}, dirName)
	if pkg == "" || '0' <= pkg[0] && pkg[0] <= '9' {
		pkg = "main"
	}
	return []byte("package " + pkg + "\n\n")
}

func scratchSiblingPackage(dir *os.Root, name string) string {
	f, err := dir.Open(name)
	if err != nil {
		return ""
	}
	defer f.Close()
	scanner := bufio.NewScanner(io.LimitReader(f, 64<<10))
	for i := 0; i < 20 && scanner.Scan(); i++ {
		if contents, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "package "); ok {
			if parts := strings.Fields(contents); len(parts) > 0 {
				return parts[0]
			}
		}
	}
	return ""
}

func (s *Scratches) recordScratchDelete(ctx context.Context, project rootedIDEProject, parent *os.Root, name, full string, info fs.FileInfo, days int) {
	if !info.IsDir() {
		if bytes, ok := scratchSnapshot(parent, name, info); ok {
			s.recordHistory(project.protected, project.path, full, bytes, "deleted", "Deleted", false, days)
		}
		return
	}
	folder, err := parent.OpenRoot(name)
	if err != nil {
		return
	}
	defer folder.Close()
	count := 0
	_ = fs.WalkDir(folder.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil || count >= 200 {
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if path != "." {
			switch entry.Name() {
			case ".git", "node_modules", "target", ".otto-local-history", ".DS_Store":
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		candidate := filepath.Join(full, path)
		if project.protected.IsDeniedDir(candidate) || project.protected.IsDeniedFile(candidate) {
			return nil
		}
		if info, err := entry.Info(); err == nil {
			if data, ok := scratchSnapshot(folder, path, info); ok {
				count++
				s.recordHistory(project.protected, project.path, candidate, data, "deleted", "Deleted", false, days)
			}
		}
		return nil
	})
}
