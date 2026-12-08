package filesystemhttp

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"otto/internal/sandbox"
	"otto/internal/secretpaths"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// SessionFiles borrows the host-file engine while restricting paths to the selected session cwd.
type SessionFiles struct {
	dataDir   string
	protected *secretpaths.ProtectedSet
}

func NewSessionFiles(dataDir string, protected *secretpaths.ProtectedSet) *SessionFiles {
	return &SessionFiles{dataDir, protected}
}

var sessionBrowsePool = make(chan struct{}, 4)
var sessionReadPool = make(chan struct{}, 4)

func (s *SessionFiles) Browse(ctx context.Context, root, rel string, restricted bool) (Browse, error) {
	v, e := filesystemWork(ctx, sessionBrowsePool, 10*time.Second, func(c context.Context) (any, error) { return s.browseSession(c, root, rel, restricted) })
	if e != nil {
		return Browse{}, e
	}
	return v.(Browse), nil
}
func (s *SessionFiles) Read(ctx context.Context, root, rel string, restricted bool) (Read, error) {
	if strings.TrimSpace(rel) == "" {
		return Read{}, invalid("path is required")
	}
	v, e := filesystemWork(ctx, sessionReadPool, 10*time.Second, func(c context.Context) (any, error) {
		if e := checkCancel(c); e != nil {
			return Read{}, e
		}
		r, e := s.readSession(root, rel, restricted)
		if e != nil {
			return r, e
		}
		return r, checkCancel(c)
	})
	if e != nil {
		return Read{}, e
	}
	return v.(Read), nil
}
func sessionResolve(root, rel string) (string, string, error) {
	rel = strings.TrimSpace(rel)
	if filepath.IsAbs(rel) {
		return "", "", invalid("path must be relative to the session's working folder (no absolute path or `..`)")
	}
	for _, p := range strings.Split(rel, string(os.PathSeparator)) {
		if p == ".." {
			return "", "", invalid("path must be relative to the session's working folder (no absolute path or `..`)")
		}
	}
	canonicalRoot, e := canonical(root)
	if e != nil {
		return "", "", core.Error{Kind: core.NotFound, Detail: "the session's working folder no longer exists"}
	}
	target, e := canonical(filepath.Join(canonicalRoot, rel))
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return "", "", core.Error{Kind: core.NotFound, Detail: rel + ": no such file in this session"}
		}
		return "", "", sessionIOError("resolve", rel, e)
	}
	if !within(target, canonicalRoot) {
		return "", "", invalid(rel + " resolves outside the session's working folder")
	}
	return canonicalRoot, target, nil
}
func sessionRelative(root, p string) string {
	r, e := filepath.Rel(root, p)
	if e != nil || r == "." {
		return ""
	}
	return displayPath(r)
}
func (s *SessionFiles) ownWork(root string) bool {
	base := s.dataDir
	if p, e := canonical(base); e == nil {
		base = p
	}
	for _, d := range sandbox.AgentDataDirectories() {
		area := filepath.Join(base, d)
		if root != area && within(root, area) {
			return true
		}
	}
	return false
}
func (s *SessionFiles) checkSession(root, target, rel string) error {
	p := s.protected
	if p == nil {
		p = secretpaths.Current()
	}
	name := asciiLower(filepath.Base(target))
	if strings.HasPrefix(name, "otto.db") || name == "secrets.json" || p.IsDeniedFile(target) || (p.InProtectedDir(target) && !s.ownWork(root)) {
		if rel == "" {
			rel = "this folder"
		}
		return forbidden(rel + " holds credentials or Otto's own state; only the root user can open it")
	}
	return nil
}
func sessionIOError(verb, rel string, e error) error {
	wrapped := filesystemError(verb, rel, e).(core.Error)
	return invalid(strings.TrimPrefix(wrapped.Detail, "OS permission denied: "))
}
func (s *SessionFiles) browseSession(ctx context.Context, root, rel string, restricted bool) (Browse, error) {
	out := Browse{Entries: []Entry{}}
	if e := checkCancel(ctx); e != nil {
		return out, e
	}
	base, dir, e := sessionResolve(root, rel)
	if e != nil {
		return out, e
	}
	if restricted {
		if e = s.checkSession(base, dir, rel); e != nil {
			return out, e
		}
	}
	m, e := os.Stat(dir)
	if e != nil {
		return out, sessionIOError("list", rel, e)
	}
	if !m.IsDir() {
		return out, invalid("not a directory: " + rel)
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return out, sessionIOError("list", rel, e)
	}
	dirs := []Entry{}
	files := []Entry{}
	for _, entry := range entries {
		if e = checkCancel(ctx); e != nil {
			return out, e
		}
		raw := filepath.Join(dir, entry.Name())
		target, e := canonical(raw)
		if e != nil || !within(target, base) {
			continue
		}
		m, e := os.Stat(target)
		if e != nil {
			continue
		}
		name := lossyUTF8([]byte(entry.Name()))
		path := sessionRelative(base, filepath.Join(dir, name))
		if m.IsDir() {
			dirs = append(dirs, Entry{Name: name, Path: path, IsDir: true, IsGitRepo: isGit(target)})
		} else if m.Mode().IsRegular() {
			files = append(files, Entry{Name: name, Path: path})
		}
	}
	less := func(rows []Entry) {
		sort.SliceStable(rows, func(i, j int) bool { return browseSortKey(rows[i].Name) < browseSortKey(rows[j].Name) })
	}
	less(dirs)
	less(files)
	out.Entries = append(dirs, files...)
	out.Path = sessionRelative(base, dir)
	out.IsGitRepo = isGit(dir)
	if dir != base {
		p := sessionRelative(base, filepath.Dir(dir))
		out.Parent = &p
	}
	return out, nil
}
func (s *SessionFiles) readSession(root, rel string, restricted bool) (Read, error) {
	out := Read{}
	base, file, e := sessionResolve(root, rel)
	if e != nil {
		return out, e
	}
	if restricted {
		if e = s.checkSession(base, file, rel); e != nil {
			return out, e
		}
	}
	b, e := readCanonicalBytes(file, maxReadBytes+1)
	if e != nil {
		return out, sessionIOError("read", rel, e)
	}
	out.Path = sessionRelative(base, file)
	out.Language = langFromPath(file)
	probe := len(b)
	if probe > 8192 {
		probe = 8192
	}
	if strings.IndexByte(string(b[:probe]), 0) >= 0 {
		out.Truncated = true
		return out, nil
	}
	out.Content = lossyUTF8(b)
	out.Truncated = len(b) > maxReadBytes || len(out.Content) > maxReadBytes
	if len(out.Content) > maxReadBytes {
		end := maxReadBytes
		for end > 0 && !utf8.RuneStart(out.Content[end]) {
			end--
		}
		out.Content = out.Content[:end]
	}
	return out, nil
}

// SessionRelativeQuery uses the same serde-compatible URL decoding as host files.
func SessionRelativeQuery(raw string) (string, string) {
	p, _, _, e := parseQuery(raw, false)
	return p, e
}
