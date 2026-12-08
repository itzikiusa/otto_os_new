package workflowhttp

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/secretpaths"
	"otto/internal/transcript"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"
)

type fileEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"is_dir"`
	IsGitRepo bool   `json:"is_git_repo"`
}
type fileBrowse struct {
	Path      string      `json:"path"`
	Parent    *string     `json:"parent"`
	IsGitRepo bool        `json:"is_git_repo"`
	Entries   []fileEntry `json:"entries"`
}
type fileRead struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Language  string `json:"language"`
	Truncated bool   `json:"truncated"`
}

func within(root, path string) bool {
	rel, e := filepath.Rel(root, path)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
func relative(root, path string) string {
	rel, e := filepath.Rel(root, path)
	if e != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}
func (h *Handler) filePath(w http.ResponseWriter, r *http.Request, a auth.Context, id string, read bool) (root, target, rel string, ok bool) {
	q, yes := query(w, r)
	if !yes {
		return
	}
	if !h.gate(w, r, a, id) {
		return
	}
	root, yes = confined(filepath.Join(h.o.DataDir, "workflow-context"), id)
	if !yes {
		problem(w, r, notfound("workflow run not found"))
		return
	}
	values := q["path"]
	if len(values) > 1 {
		httpQueryError(w, "duplicate field `path`")
		return
	}
	if len(values) == 1 {
		rel = values[0]
	}
	if read && strings.TrimSpace(rel) == "" {
		problem(w, r, invalid("path is required"))
		return
	}
	target, e := resolveFile(root, rel)
	if e != nil {
		problem(w, r, e)
		return
	}
	root, e = filepath.EvalSymlinks(root)
	if e != nil {
		problem(w, r, e)
		return
	}
	return root, target, rel, true
}
func resolveFile(root, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	joined, ok := confined(root, rel)
	if !ok {
		return "", invalid("path must be relative to the run's context dir (no absolute path or `..`)")
	}
	canonicalRoot, e := filepath.EvalSymlinks(root)
	if e != nil {
		return "", notfound("this run has no context files")
	}
	canonical, e := filepath.EvalSymlinks(joined)
	if e != nil {
		if os.IsNotExist(e) {
			return "", notfound(rel + ": no such file in this run")
		}
		return "", invalid(fmt.Sprintf("cannot resolve %s: %v", rel, e))
	}
	if !within(canonicalRoot, canonical) {
		return "", invalid(rel + " resolves outside the run's context dir")
	}
	return canonical, nil
}
func (h *Handler) browse(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	root, dir, rel, ok := h.filePath(w, r, a, p["id"], false)
	if !ok {
		return
	}
	m, e := os.Stat(dir)
	if e != nil || !m.IsDir() {
		problem(w, r, invalid("not a directory: "+rel))
		return
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		problem(w, r, invalid(fmt.Sprintf("cannot list %s: %v", rel, e)))
		return
	}
	out := fileBrowse{Path: relative(root, dir), IsGitRepo: isDir(filepath.Join(dir, ".git")), Entries: []fileEntry{}}
	if dir != root {
		out.Parent = pointer(relative(root, filepath.Dir(dir)))
	}
	for _, entry := range entries {
		if r.Context().Err() != nil {
			return
		}
		target, e := filepath.EvalSymlinks(filepath.Join(dir, entry.Name()))
		if e != nil || !within(root, target) {
			continue
		}
		m, e := os.Stat(target)
		if e != nil || !m.IsDir() && !m.Mode().IsRegular() {
			continue
		}
		out.Entries = append(out.Entries, fileEntry{entry.Name(), relative(root, filepath.Join(dir, entry.Name())), m.IsDir(), m.IsDir() && isDir(filepath.Join(target, ".git"))})
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		a, b := out.Entries[i], out.Entries[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	write(w, r, 200, out)
}
func isDir(path string) bool { m, e := os.Stat(path); return e == nil && m.IsDir() }
func (h *Handler) read(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	root, file, rel, ok := h.filePath(w, r, a, p["id"], true)
	if !ok {
		return
	}
	if !a.EffectiveUser.IsRoot && secretpaths.IsDeniedFile(file) {
		problem(w, r, forbidden(rel+" looks like a credential file; only the root user can open it"))
		return
	}
	f, e := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		problem(w, r, invalid(fmt.Sprintf("cannot read %s: %v", rel, e)))
		return
	}
	defer f.Close()
	m, e := f.Stat()
	if e != nil || !m.Mode().IsRegular() {
		problem(w, r, invalid("cannot read "+rel+": not a regular file"))
		return
	}
	b, e := io.ReadAll(io.LimitReader(f, 400*1024+1))
	if e != nil {
		problem(w, r, invalid(fmt.Sprintf("cannot read %s: %v", rel, e)))
		return
	}
	out := fileRead{Path: relative(root, file), Language: language(file)}
	probe := min(len(b), 8192)
	if strings.IndexByte(string(b[:probe]), 0) >= 0 {
		out.Truncated = true
		write(w, r, 200, out)
		return
	}
	out.Content = transcript.LossyUTF8(b)
	out.Truncated = len(b) > 400*1024 || len(out.Content) > 400*1024
	if len(out.Content) > 400*1024 {
		end := 400 * 1024
		for end > 0 && !utf8.RuneStart(out.Content[end]) {
			end--
		}
		out.Content = out.Content[:end]
	}
	write(w, r, 200, out)
}
func language(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".rs":
		return "rust"
	case ".ts", ".tsx":
		return "typescript"
	case ".js", ".jsx":
		return "javascript"
	case ".svelte", ".html", ".vue", ".xml":
		return "xml"
	case ".css":
		return "css"
	case ".scss":
		return "scss"
	case ".json":
		return "json"
	case ".md":
		return "markdown"
	case ".php":
		return "php"
	case ".sh", ".bash", ".zsh":
		return "bash"
	case ".yml", ".yaml":
		return "yaml"
	case ".toml":
		return "ini"
	case ".sql":
		return "sql"
	}
	return ""
}
func httpQueryError(w http.ResponseWriter, s string) {
	httpjson.Text(w, 400, "Failed to deserialize query string: "+s)
}
