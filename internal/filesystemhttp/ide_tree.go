package filesystemhttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/identity"
)

const (
	ideTreeEntries = 5_000
	ideTreeBytes   = 2 * 1024 * 1024
	ideTreePaths   = 200
	ideTreeScan    = 50_000
)

type ideTreeEntry struct {
	Name      string  `json:"name"`
	Path      string  `json:"path"`
	Kind      string  `json:"kind"`
	Size      int64   `json:"size"`
	Mtime     *string `json:"mtime"`
	GitStatus *string `json:"git_status"`
	Language  *string `json:"language"`
}

type ideTreeListing struct {
	Path      string         `json:"path"`
	Entries   []ideTreeEntry `json:"entries"`
	Truncated bool           `json:"truncated,omitempty"`
}

type ideTreeResult struct {
	Root             string           `json:"root"`
	Path             string           `json:"path"`
	Parent           *string          `json:"parent"`
	TargetOS         string           `json:"target_os"`
	TargetArch       string           `json:"target_arch"`
	Entries          []ideTreeEntry   `json:"entries"`
	Listings         []ideTreeListing `json:"listings,omitempty"`
	TotalEntries     int              `json:"total_entries"`
	Truncated        bool             `json:"truncated,omitempty"`
	DeferredPaths    []string         `json:"deferred_paths,omitempty"`
	EntriesTruncated bool             `json:"entries_truncated,omitempty"`
}

func (h *handler) serveIDETree(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		queryError(w, r, "invalid IDE tree query")
		return
	}
	for _, name := range []string{"kind", "root", "path", "workspace_id", "connection_id", "paths", "show_hidden", "offset", "limit"} {
		if len(query[name]) > 1 {
			queryError(w, r, "duplicate field `"+name+"`")
			return
		}
	}
	if !query.Has("root") {
		queryError(w, r, "missing field `root`")
		return
	}
	if (query.Has("kind") && query.Get("kind") != "local") || strings.TrimSpace(query.Get("connection_id")) != "" {
		problem(w, r, invalid("only local IDE file targets are supported"))
		return
	}
	hidden := query.Get("show_hidden")
	if query.Has("show_hidden") && hidden != "true" && hidden != "false" {
		queryError(w, r, "show_hidden: provided string was not `true` or `false`")
		return
	}
	offset, limit := 0, ideTreeEntries
	for key, number := range map[string]*int{"offset": &offset, "limit": &limit} {
		if query.Has(key) {
			value, err := strconv.ParseUint(query.Get(key), 10, 31)
			if err != nil {
				queryError(w, r, "invalid tree "+key)
				return
			}
			*number = int(value)
		}
	}
	limit = max(1, min(limit, ideTreeEntries))
	var paths []string
	if query.Has("paths") {
		if err := json.Unmarshal([]byte(query.Get("paths")), &paths); err != nil || paths == nil {
			problem(w, r, invalid("paths: not a JSON array of strings"))
			return
		}
	}
	seen := make(map[string]bool, len(paths))
	unique := paths[:0]
	for _, path := range paths {
		if !seen[path] {
			seen[path] = true
			unique = append(unique, path)
		}
	}
	if len(unique) > ideTreePaths {
		problem(w, r, invalid("paths: at most 200 folders per call"))
		return
	}
	value, err := filesystemWork(r.Context(), browsePool, 10*time.Second, func(ctx context.Context) (any, error) {
		return h.readIDETree(ctx, actor.EffectiveUser, query.Get("root"), query.Get("path"), unique, hidden == "true", offset, limit)
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, value)
}

func (h *handler) readIDETree(ctx context.Context, user identity.User, root, path string, paths []string, hidden bool, offset, limit int) (ideTreeResult, error) {
	var result ideTreeResult
	project, err := h.openIDEProject(ctx, user, root, false)
	if err != nil {
		return result, err
	}
	defer project.dir.Close()
	entries, dir, scanTruncated, err := h.listIDEDir(ctx, project, user, path, hidden)
	if err != nil {
		return result, err
	}
	platform, arch := runtime.GOOS, runtime.GOARCH
	if platform == "darwin" {
		platform = "macos"
	}
	if arch == "amd64" {
		arch = "x86_64"
	} else if arch == "arm64" {
		arch = "aarch64"
	}
	result = ideTreeResult{Root: displayPath(project.path), Path: displayPath(dir), TargetOS: platform, TargetArch: arch, TotalEntries: len(entries)}
	if dir != project.path {
		parent := displayPath(filepath.Dir(dir))
		result.Parent = &parent
	}
	bytesLeft := ideTreeBytes
	result.Entries, result.EntriesTruncated = ideTreePage(entries[min(offset, len(entries)):], limit, &bytesLeft)
	result.EntriesTruncated = result.EntriesTruncated || scanTruncated
	result.Truncated = result.EntriesTruncated
	count := len(result.Entries)
	for _, raw := range paths {
		if count == ideTreeEntries || bytesLeft == 0 {
			result.DeferredPaths = append(result.DeferredPaths, raw)
			result.Truncated = true
			continue
		}
		listed, _, rawTruncated, err := h.listIDEDir(ctx, project, user, raw, hidden)
		if err != nil {
			if ctx.Err() != nil {
				return result, checkCancel(ctx)
			}
			continue
		}
		page, cut := ideTreePage(listed, ideTreeEntries-count, &bytesLeft)
		if cut && len(page) == 0 && len(listed) != 0 {
			result.DeferredPaths = append(result.DeferredPaths, raw)
			result.Truncated = true
			continue
		}
		count += len(page)
		cut = cut || rawTruncated
		result.Listings = append(result.Listings, ideTreeListing{Path: raw, Entries: page, Truncated: cut})
		result.Truncated = result.Truncated || cut
	}
	return result, checkCancel(ctx)
}

func ideTreePage(entries []ideTreeEntry, limit int, bytesLeft *int) ([]ideTreeEntry, bool) {
	page := make([]ideTreeEntry, 0, min(limit, len(entries)))
	for _, entry := range entries {
		weight := 128 + len(entry.Name) + len(entry.Path)
		if len(page) == limit || weight > *bytesLeft {
			break
		}
		*bytesLeft -= weight
		page = append(page, entry)
	}
	return page, len(page) < len(entries)
}

func (h *handler) listIDEDir(ctx context.Context, project rootedIDEProject, user identity.User, raw string, hidden bool) ([]ideTreeEntry, string, bool, error) {
	rootUser := user.IsRoot
	path, err := h.ideLocalPath(raw)
	if err != nil {
		return nil, "", false, err
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(project.path, path)
	}
	dir, err := canonicalIDE(path)
	if err != nil {
		return nil, "", false, filesystemError("resolve directory", path, err)
	}
	if !within(dir, project.path) || (!rootUser && project.protected.InProtectedDir(dir)) {
		return nil, "", false, forbidden("folder is outside the accessible project root")
	}
	scratchAccess := h.o.Scratches.rootAccess(user)
	if _, allowed := scratchAccess(dir); !allowed {
		return nil, "", false, forbidden("Scratches belong to their owner")
	}
	rel, err := filepath.Rel(project.path, dir)
	if err != nil {
		return nil, "", false, invalid("invalid project directory")
	}
	before, err := os.Stat(dir)
	if err != nil {
		return nil, "", false, filesystemError("stat directory", dir, err)
	}
	folder, err := project.dir.OpenRoot(rel)
	if err != nil {
		return nil, "", false, filesystemError("open directory", dir, err)
	}
	defer folder.Close()
	opened, err := folder.Stat(".")
	if err != nil || !os.SameFile(before, opened) {
		return nil, "", false, forbidden("folder changed before open")
	}
	file, err := folder.Open(".")
	if err != nil {
		return nil, "", false, filesystemError("list directory", dir, err)
	}
	defer file.Close()
	entries := make([]ideTreeEntry, 0)
	scanned := 0
	for scanned < ideTreeScan {
		if err := checkCancel(ctx); err != nil {
			return nil, "", false, err
		}
		children, err := file.ReadDir(min(128, ideTreeScan-scanned))
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, "", false, filesystemError("read directory", dir, err)
		}
		scanned += len(children)
		for _, child := range children {
			name := child.Name()
			if !hidden && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "__debug_bin")) {
				continue
			}
			path := filepath.Join(dir, name)
			if _, allowed := scratchAccess(path); !allowed {
				continue
			}
			if !rootUser && (project.protected.IsDeniedFile(path) || project.protected.InProtectedDir(path)) {
				continue
			}
			info, err := folder.Lstat(name)
			if err != nil {
				continue
			}
			kind := "file"
			if info.Mode()&os.ModeSymlink != 0 {
				kind = "symlink"
				if dest, err := canonicalIDE(path); err == nil {
					if !within(dest, project.path) || (!rootUser && (project.protected.InProtectedDir(dest) || project.protected.IsDeniedFile(dest))) {
						continue
					}
					if _, allowed := scratchAccess(dest); !allowed {
						continue
					}
					if followed, err := folder.Stat(name); err == nil {
						info = followed
					}
				}
			}
			var language *string
			if info.IsDir() {
				kind = "dir"
			} else if kind == "file" && !info.Mode().IsRegular() {
				continue
			} else if value := ideLanguage(path); value != "plaintext" {
				language = &value
			}
			mtime := info.ModTime().UTC().Format(time.RFC3339Nano)
			entries = append(entries, ideTreeEntry{Name: displayPath(name), Path: displayPath(path), Kind: kind, Size: info.Size(), Mtime: &mtime, Language: language})
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if a, b := entries[i].Kind == "dir", entries[j].Kind == "dir"; a != b {
			return a
		}
		return asciiLower(entries[i].Name) < asciiLower(entries[j].Name)
	})
	return entries, dir, scanned == ideTreeScan, nil
}
