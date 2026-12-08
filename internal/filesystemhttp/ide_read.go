package filesystemhttp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/fsidentity"
	"otto/internal/identity"
	"otto/internal/sandbox"
	"otto/internal/secretpaths"
	"otto/internal/state"
	"otto/internal/workspaces"
)

const maxIDEFileBytes = 4 * 1024 * 1024

type ideProjectPolicy func(context.Context, identity.User, string, *secretpaths.ProtectedSet, bool) error

// WorkspaceRepoPathLister resolves registered repository roots for a workspace
// when the Git runtime is installed. A nil or neutral lister preserves ordinary
// workspace RootPath authorization without coupling filesystemhttp to gitservice.
type WorkspaceRepoPathLister interface {
	ListWorkspaceRepoPaths(ctx context.Context, workspaceID string) ([]string, error)
}

// NeutralWorkspaceRepoPathLister returns no registered git repository roots
// when the Git runtime is absent, preserving workspace RootPath access and saved settings.
type NeutralWorkspaceRepoPathLister struct{}

func (NeutralWorkspaceRepoPathLister) ListWorkspaceRepoPaths(context.Context, string) ([]string, error) {
	return nil, nil
}

// NewNeutralWorkspaceRepoPathLister returns a default-safe neutral repo-path lister.
func NewNeutralWorkspaceRepoPathLister() WorkspaceRepoPathLister {
	return NeutralWorkspaceRepoPathLister{}
}

// NewIDEProjectPolicy grants a local project root from actual workspace
// membership or optional registered repositories supplied by repos.
// When repos is omitted or nil, NeutralWorkspaceRepoPathLister is used.
// A request workspace ID confers nothing.
func NewIDEProjectPolicy(store *state.Store, repos ...WorkspaceRepoPathLister) ideProjectPolicy {
	ws := workspaces.New(store)
	var repoLister WorkspaceRepoPathLister = NewNeutralWorkspaceRepoPathLister()
	if len(repos) > 0 && repos[0] != nil {
		repoLister = repos[0]
	}
	return func(ctx context.Context, user identity.User, root string, protected *secretpaths.ProtectedSet, write bool) error {
		if protected.IsDeniedDir(root) {
			return forbidden("target root holds protected credentials; access denied")
		}
		if user.IsRoot {
			return nil
		}
		if why := protected.SubtreeRootDenial(root); why != nil {
			return forbidden(*why + "; only the root user can open it")
		}
		member, err := ws.ListForUser(ctx, user.ID)
		if err != nil {
			return err
		}
		under := func(raw string) bool {
			base, err := canonicalIDE(raw)
			return err == nil && protected.SubtreeRootDenial(base) == nil && within(root, base)
		}
		for _, workspace := range member {
			if write && workspace.MyRole < workspaces.Editor {
				continue
			}
			if under(workspace.RootPath) {
				return nil
			}
			registered, err := repoLister.ListWorkspaceRepoPaths(ctx, workspace.ID)
			if err != nil {
				return err
			}
			for i := range registered {
				if under(registered[i]) {
					return nil
				}
			}
		}
		return forbidden("target root is not inside a workspace you have permission to access")
	}
}

type ideFileRead struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Language  string `json:"language"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Binary    bool   `json:"binary"`
	ReadOnly  bool   `json:"read_only"`
	Truncated bool   `json:"truncated"`
	LineCount int    `json:"line_count"`
}

func (h *handler) serveIDERead(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	query := make(map[string]string, 5)
	for _, item := range strings.Split(r.URL.RawQuery, "&") {
		key, val, _ := strings.Cut(item, "=")
		key = queryDecode(key)
		switch key {
		case "kind", "root", "path", "workspace_id", "connection_id", "include":
			if _, exists := query[key]; exists {
				queryError(w, r, "duplicate field `"+key+"`")
				return
			}
			query[key] = queryDecode(val)
		}
	}
	for _, field := range []string{"root", "path"} {
		if _, present := query[field]; !present {
			queryError(w, r, "missing field `"+field+"`")
			return
		}
	}
	if kind, set := query["kind"]; (set && kind != "local") || strings.TrimSpace(query["connection_id"]) != "" {
		problem(w, r, invalid("only local IDE file targets are supported"))
		return
	}
	value, err := filesystemWork(r.Context(), readPool, 10*time.Second, func(ctx context.Context) (any, error) {
		return h.readIDEFile(ctx, actor.EffectiveUser, query["root"], query["path"])
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, value)
}

func (h *handler) ideLocalPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		uri, err := url.Parse(trimmed)
		if err != nil || uri.User != nil || (uri.Host != "" && !strings.EqualFold(uri.Host, "localhost")) || !filepath.IsAbs(uri.Path) {
			return "", invalid("invalid local file URI")
		}
		raw = uri.Path
	} else if strings.Contains(raw, "://") || strings.HasPrefix(raw, "jar:") {
		return "", invalid("only local regular files are supported")
	}
	return h.expand(raw)
}

type rootedIDEFile struct {
	dir  *os.Root
	path string
	name string
}

func canonicalIDE(path string) (string, error) {
	if path == "" {
		return "", syscall.ENOENT
	}
	return fsidentity.Canonical(path)
}

type rootedIDEProject struct {
	dir       *os.Root
	path      string
	protected *secretpaths.ProtectedSet
}

func (h *handler) openIDEProject(ctx context.Context, user identity.User, rawRoot string, write bool) (rootedIDEProject, error) {
	rootInput, err := h.ideLocalPath(rawRoot)
	if err != nil {
		return rootedIDEProject{}, err
	}
	if !filepath.IsAbs(rootInput) {
		return rootedIDEProject{}, invalid("target root must be an absolute local directory")
	}
	root, err := canonicalIDE(rootInput)
	if err != nil {
		return rootedIDEProject{}, filesystemError("resolve workspace root", rootInput, err)
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return rootedIDEProject{}, filesystemError("stat workspace root", root, err)
	}
	if !rootInfo.IsDir() {
		return rootedIDEProject{}, invalid("target root is not a directory")
	}
	home, _ := h.o.Home()
	protected := secretpaths.NewProtectedSet(secretpaths.Env{Home: home, DataDir: h.o.DataDir, LogDir: h.o.LogDir})
	if err = h.o.IDEProject(ctx, user, root, protected, write); err != nil {
		return rootedIDEProject{}, err
	}
	confined, err := os.OpenRoot(root)
	if err != nil {
		return rootedIDEProject{}, filesystemError("open workspace root", root, err)
	}
	openedRoot, err := confined.Stat(".")
	if err != nil || !os.SameFile(rootInfo, openedRoot) {
		confined.Close()
		return rootedIDEProject{}, forbidden("workspace root changed before open")
	}
	return rootedIDEProject{dir: confined, path: root, protected: protected}, nil
}

func (h *handler) resolveIDEFile(ctx context.Context, user identity.User, rawRoot, rawPath string, write bool) (rootedIDEFile, error) {
	var out rootedIDEFile
	project, err := h.openIDEProject(ctx, user, rawRoot, write)
	if err != nil {
		return out, err
	}
	defer project.dir.Close()
	root, protected := project.path, project.protected
	path, err := h.ideLocalPath(rawPath)
	if err != nil {
		return out, err
	}
	if path == "" || path == "." {
		return out, invalid("file path must not be empty")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	resolved, err := canonicalIDE(path)
	if err != nil {
		if write && errors.Is(err, os.ErrNotExist) {
			// A Save must never turn a deleted editor tab into a new file.
			parent, parentErr := canonicalIDE(filepath.Dir(path))
			if parentErr == nil {
				if !within(parent, root) {
					return out, forbidden("file path escapes workspace root")
				}
				return out, core.Error{Kind: core.Conflict, Detail: "file '" + filepath.Join(parent, filepath.Base(path)) + "' was deleted on disk before save"}
			}
		}
		return out, filesystemError("resolve file", path, err)
	}
	if !within(resolved, root) {
		return out, forbidden("file path escapes workspace root")
	}
	if _, allowed := h.o.Scratches.RootAccess(user, resolved); !allowed {
		return out, forbidden("Scratches belong to their owner")
	}
	if !user.IsRoot {
		if protected.InProtectedDir(resolved) || protected.IsDeniedFile(resolved) {
			return out, forbidden("file path holds protected credentials or Otto state; access denied")
		}
		if write && sandbox.IsProjectControlPath(resolved) {
			return out, forbidden("only the root user can change git or agent control paths")
		}
	}
	parent := filepath.Dir(resolved)
	rel, err := filepath.Rel(root, parent)
	if err != nil || !within(parent, root) {
		return out, invalid("invalid workspace-relative file path")
	}
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return out, filesystemError("stat file directory", parent, err)
	}

	dir, err := project.dir.OpenRoot(rel)
	if err != nil {
		return out, filesystemError("open file directory", parent, err)
	}
	openedParent, err := dir.Stat(".")
	if err != nil || !os.SameFile(parentInfo, openedParent) {
		dir.Close()
		return out, forbidden("file directory changed before open")
	}
	return rootedIDEFile{dir: dir, path: resolved, name: filepath.Base(resolved)}, nil
}

func (f rootedIDEFile) open() (*os.File, os.FileInfo, error) {
	before, err := f.dir.Lstat(f.name)
	if err != nil {
		return nil, nil, filesystemError("stat file", f.path, err)
	}
	if !before.Mode().IsRegular() {
		return nil, nil, invalid("not a regular file: " + f.path)
	}
	file, err := f.dir.OpenFile(f.name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, filesystemError("open file", f.path, err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, filesystemError("stat file", f.path, err)
	}
	if !info.Mode().IsRegular() || !os.SameFile(before, info) {
		file.Close()
		return nil, nil, forbidden("file changed before open")
	}
	return file, info, nil
}

func (h *handler) readIDEFile(ctx context.Context, user identity.User, rawRoot, rawPath string) (ideFileRead, error) {
	var out ideFileRead
	target, err := h.resolveIDEFile(ctx, user, rawRoot, rawPath, false)
	if err != nil {
		return out, err
	}
	defer target.dir.Close()
	file, info, err := target.open()
	if err != nil {
		return out, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxIDEFileBytes+1))
	if err != nil {
		return out, filesystemError("read file", target.path, err)
	}
	return buildIDEFileRead(target.path, info, data), checkCancel(ctx)
}

func buildIDEFileRead(path string, info os.FileInfo, data []byte) ideFileRead {
	out := ideFileRead{Path: displayPath(path), Language: ideLanguage(path), Size: info.Size(), ReadOnly: info.Mode().Perm()&0222 == 0}
	out.Truncated = len(data) > maxIDEFileBytes
	if out.Truncated {
		data = data[:maxIDEFileBytes]
	}
	if bytes.IndexByte(data, 0) >= 0 {
		out.Binary, out.ReadOnly, out.Truncated = true, true, true
	} else {
		if out.Truncated {
			start := len(data) - 1
			for start > 0 && !utf8.RuneStart(data[start]) {
				start--
			}
			if !utf8.FullRune(data[start:]) {
				data = data[:start]
			}
		}
		out.Binary = !utf8.Valid(data)
		out.ReadOnly = out.ReadOnly || out.Truncated || out.Binary
		if out.Binary {
			out.Content = lossyUTF8(data)
		} else {
			out.Content = string(data)
		}
		out.LineCount = strings.Count(out.Content, "\n")
		if out.Content != "" && !strings.HasSuffix(out.Content, "\n") {
			out.LineCount++
		}
	}
	sum := sha256.Sum256(data)
	out.SHA256 = hex.EncodeToString(sum[:])
	return out
}
