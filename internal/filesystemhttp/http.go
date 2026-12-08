// Package filesystemhttp implements the OS-account host file picker/read APIs.
// It imposes the source credential guards, not workspace-root confinement.
package filesystemhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
)

type Options struct {
	Resolve         func(*http.Request) (auth.Context, error)
	Authorize       func(*http.Request, auth.Context) error
	Home            func() (string, bool)
	DataDir, LogDir string
	IDEProject      ideProjectPolicy
	IDEState        *state.Store
	Scratches       *Scratches
}
type handler struct{ o Options }
type Entry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"is_dir"`
	IsGitRepo bool   `json:"is_git_repo"`
}
type Browse struct {
	Path      string  `json:"path"`
	Parent    *string `json:"parent"`
	IsGitRepo bool    `json:"is_git_repo"`
	Entries   []Entry `json:"entries"`
}
type Stat struct {
	Path      string `json:"path"`
	IsDir     bool   `json:"is_dir"`
	IsGitRepo bool   `json:"is_git_repo"`
}
type Read struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Language  string `json:"language"`
	Truncated bool   `json:"truncated"`
}

var browsePool = make(chan struct{}, 4)
var statPool = make(chan struct{}, 8)
var readPool = make(chan struct{}, 4)

func New(o Options) (http.Handler, error) {
	if o.Resolve == nil || o.Authorize == nil {
		return nil, errors.New("filesystem requires authentication and actual feature policy")
	}
	if o.Home == nil {
		o.Home = func() (string, bool) { h, ok := os.LookupEnv("HOME"); return h, ok && h != "" }
	}
	return &handler{o}, nil
}
func NewPolicy(store *state.Store) func(*http.Request, auth.Context) error {
	if store == nil {
		return nil
	}
	grants := access.NewGrantsRepo(store)
	return func(r *http.Request, a auth.Context) error {
		return grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, access.Edit, "requires agents:edit")
	}
}
func invalid(s string) error   { return core.Error{Kind: core.Invalid, Detail: s} }
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, body := core.AsProblem(e)
	respond(w, r, status, body)
}
func respond(w http.ResponseWriter, r *http.Request, status int, v any) {
	b, e := json.Marshal(v)
	if e != nil {
		status = 500
		b = []byte(`{"code":"internal","message":"internal: encode filesystem response"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
func queryError(w http.ResponseWriter, r *http.Request, s string) {
	b := "Failed to deserialize query string: " + s
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(400)
	if r.Method != "HEAD" {
		_, _ = w.Write([]byte(b))
	}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	pathName := r.URL.EscapedPath()
	if h.o.Scratches != nil && (pathName == "/api/v1/scratches" || pathName == "/api/v1/scratches/file") {
		h.serveScratches(w, r, pathName == "/api/v1/scratches/file")
		return
	}
	ideFile := pathName == "/api/v1/ide/fs/file" && h.o.IDEProject != nil
	ideSettings := pathName == "/api/v1/ide/environments" && h.o.IDEProject != nil && h.o.IDEState != nil
	ideConfigSave := pathName == "/api/v1/ide/run-configs" && h.o.IDEProject != nil && h.o.IDEState != nil
	rawConfigID, configIDRoute := strings.CutPrefix(pathName, "/api/v1/ide/run-configs/")
	ideConfigDelete := configIDRoute && h.o.IDEProject != nil && h.o.IDEState != nil
	ideFormat := pathName == "/api/v1/ide/lsp/format" && h.o.IDEProject != nil
	ideTree := pathName == "/api/v1/ide/fs/tree" && h.o.IDEProject != nil
	ideNotebookKernels := pathName == "/api/v1/ide/notebooks/kernels" && h.o.IDEProject != nil && h.o.IDEState != nil
	ideHistoryRestore := h.o.Scratches != nil && h.o.IDEProject != nil && pathName == "/api/v1/ide/history/restore"
	ideHistory := h.o.Scratches != nil && h.o.IDEProject != nil &&
		(pathName == "/api/v1/ide/history/list" || pathName == "/api/v1/ide/history/entry")
	ideMutation := pathName == "/api/v1/ide/fs/mutate" && h.o.Scratches != nil && h.o.IDEProject != nil
	action := strings.TrimPrefix(pathName, "/api/v1/fs/")
	if !ideFile && !ideTree && !ideFormat && !ideMutation && !ideSettings && !ideNotebookKernels && !ideHistory && !ideHistoryRestore && !ideConfigSave && !ideConfigDelete && action != "browse" && action != "read" && action != "stat" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	postOnly := ideHistoryRestore || ideConfigSave || ideFormat || ideNotebookKernels
	if (postOnly && r.Method != "POST") || (ideConfigDelete && r.Method != "DELETE") ||
		(r.Method != "GET" && r.Method != "HEAD" && !((ideFile || ideSettings) && r.Method == "PUT") &&
			!((ideMutation || postOnly) && r.Method == "POST") && !(ideConfigDelete && r.Method == "DELETE")) {
		allow := "GET,HEAD"
		if ideFile || ideSettings {
			allow += ",PUT"
		}
		if postOnly {
			allow = "POST"
		}
		if ideConfigDelete {
			allow = "DELETE"
		}
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if a.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return
	}
	if a.ManagedSessionID != nil || a.MCPSessionID != nil {
		problem(w, r, forbidden("an agent session credential cannot read host files"))
		return
	}
	if a.Scope != nil {
		s := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			s = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(s))
		return
	}
	// Match the IDE target read gate, including authorized workspace viewers.
	if ideSettings && r.Method != "PUT" {
		h.serveIDESavedSettings(w, r, a)
		return
	}
	if e = h.o.Authorize(r, a); e != nil {
		problem(w, r, e)
		return
	}
	if ideNotebookKernels {
		h.serveIDENotebookKernels(w, r, a)
		return
	}
	if ideConfigDelete {
		h.serveIDEDeleteRunConfig(w, r, a, rawConfigID)
		return
	}
	if ideConfigSave {
		h.serveIDESaveRunConfig(w, r, a)
		return
	}
	if ideSettings {
		h.serveIDEShellInheritanceOptOut(w, r, a)
		return
	}
	if ideHistoryRestore {
		h.serveScratchRestore(w, r, a)
		return
	}
	if ideHistory {
		h.serveScratchHistory(w, r, a, pathName == "/api/v1/ide/history/list")
		return
	}
	if ideFormat {
		h.serveIDEFormat(w, r, a)
		return
	}
	if ideMutation {
		h.serveScratchMutation(w, r, a)
		return
	}
	if ideTree {
		h.serveIDETree(w, r, a)
		return
	}
	if ideFile {
		if r.Method == "PUT" {
			h.serveIDEWrite(w, r, a)
		} else {
			h.serveIDERead(w, r, a)
		}
		return
	}
	path, present, files, queryErr := parseQuery(r.URL.RawQuery, action == "browse")
	if queryErr != "" {
		queryError(w, r, queryErr)
		return
	}
	if !present && action != "browse" {
		queryError(w, r, "missing field `path`")
		return
	}
	if h.o.Scratches != nil && !a.EffectiveUser.IsRoot && path != "" {
		if expanded, err := h.expand(path); err == nil {
			if actual, err := canonicalIDE(expanded); err == nil {
				if _, allowed := h.o.Scratches.RootAccess(a.EffectiveUser, actual); !allowed {
					problem(w, r, forbidden("Scratches belong to their owner"))
					return
				}
			}
		}
	}
	pool, deadline := browsePool, 10*time.Second
	if action == "stat" {
		pool, deadline = statPool, 5*time.Second
	}
	if action == "read" {
		pool = readPool
	}
	value, e := filesystemWork(r.Context(), pool, deadline, func(ctx context.Context) (any, error) {
		switch action {
		case "browse":
			return h.browse(ctx, path, files, !a.EffectiveUser.IsRoot)
		case "stat":
			return h.stat(path, !a.EffectiveUser.IsRoot)
		default:
			return h.read(ctx, path, !a.EffectiveUser.IsRoot)
		}
	})
	if e != nil {
		problem(w, r, e)
		return
	}
	respond(w, r, 200, value)
}

// serde_urlencoded tolerates malformed percent escapes and replaces malformed
// UTF-8; known duplicate struct fields are still rejected.
func queryDecode(s string) string {
	b := []byte{}
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			b = append(b, ' ')
		} else if s[i] == '%' && i+2 < len(s) {
			v, e := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if e == nil {
				b = append(b, byte(v))
				i += 2
			} else {
				b = append(b, s[i])
			}
		} else {
			b = append(b, s[i])
		}
	}
	return displayPath(string(b))
}
func parseQuery(raw string, browse bool) (path string, present, files bool, failure string) {
	seenFiles := false
	for _, item := range strings.Split(raw, "&") {
		if item == "" {
			continue
		}
		k, v, _ := strings.Cut(item, "=")
		k, v = queryDecode(k), queryDecode(v)
		switch k {
		case "path":
			if present {
				return "", false, false, "duplicate field `path`"
			}
			present = true
			path = v
		case "files":
			if !browse {
				continue
			}
			if seenFiles {
				return "", false, false, "duplicate field `files`"
			}
			seenFiles = true
			switch v {
			case "true":
				files = true
			case "false":
			default:
				return "", false, false, "files: provided string was not `true` or `false`"
			}
		}
	}
	return
}

func filesystemWork(ctx context.Context, pool chan struct{}, deadline time.Duration, work func(context.Context) (any, error)) (any, error) {
	select {
	case pool <- struct{}{}:
	default:
		return nil, core.Error{Kind: core.Conflict, Detail: "Filesystem access is busy. Retry shortly."}
	}
	jobCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		v any
		e error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-pool }()
		defer func() {
			if p := recover(); p != nil {
				done <- result{e: core.Error{Kind: core.Internal, Detail: fmt.Sprint("Filesystem task failed: ", p)}}
			}
		}()
		v, e := work(jobCtx)
		done <- result{v, e}
	}()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case out := <-done:
		return out.v, out.e
	case <-ctx.Done():
		return nil, canceled()
	case <-timer.C:
		return nil, core.Error{Kind: core.Upstream, Detail: "Filesystem access timed out. Retry or choose another path."}
	}
}
func canceled() error { return core.Error{Kind: core.Conflict, Detail: "Folder browsing canceled"} }
func checkCancel(ctx context.Context) error {
	if ctx.Err() != nil {
		return canceled()
	}
	return nil
}
func filesystemError(action, path string, e error) error {
	kind := core.Invalid
	if errors.Is(e, os.ErrPermission) {
		kind = core.Forbidden
	} else if errors.Is(e, os.ErrNotExist) {
		kind = core.NotFound
	}
	detail := e.Error()
	var pe *os.PathError
	if errors.As(e, &pe) {
		detail = pe.Err.Error()
	}
	var errno syscall.Errno
	if errors.As(e, &errno) {
		if len(detail) > 0 {
			detail = strings.ToUpper(detail[:1]) + detail[1:]
		}
		detail += fmt.Sprintf(" (os error %d)", errno)
	}
	message := "cannot " + action + " " + path + ": " + detail
	if kind == core.Forbidden {
		message = "OS permission denied: " + message
	}
	return core.Error{Kind: kind, Detail: message}
}
func (h *handler) expand(path string) (string, error) {
	if strings.HasPrefix(path, "~") && path != "~" && !strings.HasPrefix(path, "~/") {
		return "", invalid(fmt.Sprintf("unsupported home path %q: use ~/… or an absolute path", path))
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, ok := h.o.Home(); ok {
			if path == "~" {
				return home, nil
			}
			return strings.TrimRight(home, "/") + "/" + path[2:], nil
		}
	}
	return path, nil
}
func canonical(path string) (string, error) {
	if path == "" {
		return "", syscall.ENOENT
	}
	v, e := filepath.EvalSymlinks(path)
	if e != nil {
		return "", e
	}
	return filepath.Abs(v)
}
func isGit(path string) bool {
	m, e := os.Stat(filepath.Join(path, ".git"))
	return e == nil && m.IsDir()
}
func (h *handler) denyRaw(path string) error {
	if path == "" {
		path = "~"
	}
	expanded, e := h.expand(path)
	if e != nil {
		return e
	}
	p, e := canonical(expanded)
	if e != nil {
		return nil
	}
	return h.deny(p)
}
func (h *handler) browse(ctx context.Context, path string, files, restricted bool) (Browse, error) {
	out := Browse{}
	if e := checkCancel(ctx); e != nil {
		return out, e
	}
	if restricted {
		if e := h.denyRaw(path); e != nil {
			return out, e
		}
	}
	if path == "" {
		path = "~"
	}
	expanded, e := h.expand(path)
	if e != nil {
		return out, e
	}
	m, e := os.Stat(expanded)
	if e != nil {
		return out, filesystemError("access directory", expanded, e)
	}
	if !m.IsDir() {
		return out, invalid("not a directory: " + expanded)
	}
	p, e := canonical(expanded)
	if e != nil {
		return out, filesystemError("resolve directory", expanded, e)
	}
	if e = checkCancel(ctx); e != nil {
		return out, e
	}
	f, e := os.Open(p)
	if e != nil {
		return out, filesystemError("list directory", p, e)
	}
	defer f.Close()
	entries, e := f.ReadDir(-1)
	if e != nil {
		return out, filesystemError("list directory", p, e)
	}
	dirs, regular := []Entry{}, []Entry{}
	for _, entry := range entries {
		if e = checkCancel(ctx); e != nil {
			return out, e
		}
		ep := filepath.Join(p, entry.Name())
		// Like Rust DirEntry::file_type, use readdir's type metadata. An
		// unconditional child lstat both adds work and wrongly requires search
		// permission merely to list a readable directory. Follow only symlinks.
		kind := entry.Type()
		if kind&os.ModeSymlink != 0 {
			m, e := os.Stat(ep)
			if e != nil {
				continue
			}
			kind = m.Mode().Type()
		}
		v := Entry{Name: displayPath(entry.Name()), Path: displayPath(ep), IsDir: kind.IsDir()}
		if kind.IsDir() {
			v.IsGitRepo = isGit(ep)
			dirs = append(dirs, v)
		} else if kind.IsRegular() && files {
			regular = append(regular, v)
		}
	}
	keys := make(map[string]string, len(dirs)+len(regular))
	for _, group := range [][]Entry{dirs, regular} {
		for _, entry := range group {
			keys[entry.Name] = browseSortKey(entry.Name)
		}
	}
	sort.SliceStable(dirs, func(i, j int) bool { return keys[dirs[i].Name] < keys[dirs[j].Name] })
	sort.SliceStable(regular, func(i, j int) bool { return keys[regular[i].Name] < keys[regular[j].Name] })
	out = Browse{Path: displayPath(p), IsGitRepo: isGit(p), Entries: append(dirs, regular...)}
	parent := filepath.Dir(p)
	if parent != p {
		out.Parent = &parent
	}
	return out, checkCancel(ctx)
}
func (h *handler) stat(path string, restricted bool) (Stat, error) {
	out := Stat{}
	if restricted {
		if e := h.denyRaw(path); e != nil {
			return out, e
		}
	}
	if strings.TrimSpace(path) == "" {
		return out, invalid("path is required")
	}
	expanded, e := h.expand(strings.TrimSpace(path))
	if e != nil {
		return out, e
	}
	p, e := canonical(expanded)
	if e != nil {
		return out, filesystemError("access", expanded, e)
	}
	m, e := os.Stat(p)
	if e != nil {
		return out, filesystemError("access", p, e)
	}
	return Stat{displayPath(p), m.IsDir(), m.IsDir() && isGit(p)}, nil
}

// displayPath preserves Rust Path::to_string_lossy/String::from_utf8_lossy.
func displayPath(raw string) string { return lossyUTF8([]byte(raw)) }

func browseSortKey(name string) string { return cases.Lower(language.Und).String(name) }
