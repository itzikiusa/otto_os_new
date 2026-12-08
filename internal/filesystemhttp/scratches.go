package filesystemhttp

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/keyedlocks"
	"otto/internal/secretpaths"
	"otto/internal/state"
)

const maxScratchFile = 5 << 20

type Scratches struct {
	store       *state.Store
	grants      *access.GrantsRepo
	home        string
	dataDir     string
	guard       func(*http.Request, auth.Context, string) error
	exports     *keyedlocks.Locks[string]
}

func ScratchesHome(home string, env func(string) (string, bool)) string {
	if path, _ := env("OTTO_SCRATCHES_HOME"); path != "" {
		return path
	}
	return filepath.Join(home, "Otto", "Scratches")
}

func NewScratches(store *state.Store, home, dataDir string, guard func(*http.Request, auth.Context, string) error) *Scratches {
	return &Scratches{store: store, grants: access.NewGrantsRepo(store), home: home, dataDir: dataDir,
		guard: guard, exports: keyedlocks.New[string]()}
}

func scratchUserSegment(userID string) string {
	var valid strings.Builder
	for _, ch := range userID {
		if 'a' <= ch && ch <= 'z' || 'A' <= ch && ch <= 'Z' || '0' <= ch && ch <= '9' || ch == '-' || ch == '_' {
			valid.WriteRune(ch)
		}
	}
	if valid.Len() == 0 {
		return "_"
	}
	return valid.String()
}

// Compare with the canonical home, but keep the authenticated leaf literal.
// A symlink named for a user must never grant that user another owner's root.
func (s *Scratches) rootAccess(user identity.User) func(string) (bool, bool) {
	if s == nil {
		return func(string) (bool, bool) { return false, true }
	}
	home, err := canonicalIDE(s.home)
	if err != nil {
		return func(string) (bool, bool) { return false, true }
	}
	own := filepath.Join(home, scratchUserSegment(user.ID))
	return func(path string) (bool, bool) {
		if !within(path, home) {
			return false, true
		}
		return true, user.IsRoot || within(path, own)
	}
}

// RootAccess expects a canonical path, as supplied by the IDE target resolver.
func (s *Scratches) RootAccess(user identity.User, path string) (bool, bool) {
	return s.rootAccess(user)(path)
}

// ScratchRootAccess supplies the same owner boundary to the local LSP
// resolver without giving it access to the scratch data or archive writer.
func ScratchRootAccess(home string) func(identity.User, string) (bool, bool) {
	scope := &Scratches{home: home}
	return func(user identity.User, path string) (bool, bool) {
		if resolved, err := canonicalIDE(path); err == nil {
			path = resolved
		}
		return scope.RootAccess(user, path)
	}
}

func (s *Scratches) ProjectPolicy(other ideProjectPolicy) ideProjectPolicy {
	return func(ctx context.Context, user identity.User, root string, protected *secretpaths.ProtectedSet, write bool) error {
		if matched, allowed := s.RootAccess(user, root); matched {
			if !allowed {
				return forbidden("Scratches belong to their owner")
			}
			if protected.IsDeniedDir(root) || (!user.IsRoot && protected.InProtectedDir(root)) {
				return forbidden("target root holds protected credentials or Otto state")
			}
			return nil
		}
		return other(ctx, user, root, protected, write)
	}
}

func (s *Scratches) open(ctx context.Context, user identity.User) (string, *os.Root, error) {
	seg := scratchUserSegment(user.ID)
	if err := os.MkdirAll(s.home, 0777); err != nil {
		return "", nil, scratchInternal("create scratches home", err)
	}
	home, err := canonicalIDE(s.home)
	if err != nil {
		return "", nil, scratchInternal("resolve scratches home", err)
	}
	folder, err := os.OpenRoot(home)
	if err != nil {
		return "", nil, scratchInternal("open scratches home", err)
	}
	defer folder.Close()
	if err = folder.Mkdir(seg, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", nil, scratchInternal("create scratches folder", err)
	}
	before, err := folder.Lstat(seg)
	if err != nil || !before.IsDir() {
		return "", nil, forbidden("the caller's Scratches path is not an owned directory")
	}
	root, err := folder.OpenRoot(seg)
	if err != nil {
		return "", nil, scratchInternal("open scratches folder", err)
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(before, actual) {
		root.Close()
		return "", nil, forbidden("the caller's Scratches folder changed before open")
	}
	path := filepath.Join(home, seg)
	if err = s.export(ctx, user.ID, root); err != nil {
		root.Close()
		return "", nil, err
	}
	return path, root, nil
}

var scratchWriteSchema = httpjson.Schema{Name: "WriteReq", Fields: []httpjson.Field{
	{Name: "path", Kind: httpjson.String, Required: true},
	{Name: "content", Kind: httpjson.String, Required: true},
}}

type scratchMeta struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modified_at"`
}

func newScratchMeta(path string, info fs.FileInfo) scratchMeta {
	return scratchMeta{
		Path: strings.ReplaceAll(displayPath(filepath.ToSlash(path)), "\\", "/"), Size: info.Size(),
		ModifiedAt: info.ModTime().UTC().Format("2006-01-02T15:04:05.999999999+00:00"),
	}
}

func (h *handler) serveScratches(w http.ResponseWriter, r *http.Request, fileRoute bool) {
	s := h.o.Scratches
	actor, err := h.o.Resolve(r)
	if err != nil {
		problem(w, r, err)
		return
	}
	write := r.Method == http.MethodPut && fileRoute
	if !write && r.Method != http.MethodGet && r.Method != http.MethodHead {
		allow := "GET,HEAD"
		if fileRoute {
			allow += ",PUT"
		}
		w.Header().Set("Allow", allow)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	need := access.View
	if write {
		need = access.Edit
	}
	if actor.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if actor.MCPOnly || actor.Scope != nil {
		problem(w, r, forbidden("this credential cannot access Scratches"))
		return
	}
	if err := s.grants.CheckGlobal(r.Context(), actor.EffectiveUser, access.Agents, need, "requires Agents access to Scratches"); err != nil {
		problem(w, r, err)
		return
	}
	if s.guard != nil {
		if err := s.guard(r, actor, ""); err != nil {
			problem(w, r, err)
			return
		}
	}
	var input, content string
	if write {
		fields, ok := httpjson.DecodeLimit(w, r, scratchWriteSchema, maxScratchFile+(64<<10))
		if !ok {
			return
		}
		input, content = *httpjson.StringField(fields, "path"), *httpjson.StringField(fields, "content")
		if len(content) > maxScratchFile {
			problem(w, r, invalid("content is larger than 5 MB"))
			return
		}
	} else {
		field := "query"
		if fileRoute {
			field = "path"
		}
		var ok bool
		input, ok = scratchQuery(w, r, field, fileRoute)
		if !ok {
			return
		}
	}
	value, err := filesystemWork(r.Context(), readPool, 10*time.Second, func(ctx context.Context) (any, error) {
		path, root, err := s.open(ctx, actor.EffectiveUser)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		if !fileRoute {
			files, err := listScratchFiles(ctx, root, input)
			if err != nil {
				return nil, err
			}
			return struct {
				Root  string        `json:"root"`
				Files []scratchMeta `json:"files"`
			}{path, files}, nil
		}
		rel, err := scratchRelativePath(path, input)
		if err != nil {
			return nil, err
		}
		if write {
			return s.write(ctx, path, root, rel, content, h.scratchHistoryProtection())
		}
		return readScratchFile(root, rel, input)
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, value)
}

func scratchQuery(w http.ResponseWriter, r *http.Request, field string, required bool) (string, bool) {
	var result string
	found := false
	for _, item := range strings.Split(r.URL.RawQuery, "&") {
		key, value, _ := strings.Cut(item, "=")
		if queryDecode(key) != field {
			continue
		}
		if found {
			queryError(w, r, "duplicate field `"+field+"`")
			return "", false
		}
		result, found = queryDecode(value), true
	}
	if required && !found {
		queryError(w, r, "missing field `"+field+"`")
		return "", false
	}
	return result, true
}

func scratchRelativePath(root, raw string) (string, error) {
	rel := strings.TrimSpace(raw)
	if rel == "" || rel == "." || strings.HasPrefix(rel, "./") || filepath.IsAbs(rel) || strings.ContainsRune(rel, 0) {
		return "", invalid("`path` must be a relative file path inside the Scratches folder (no `..`)")
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == ".." {
			return "", invalid("`path` must be a relative file path inside the Scratches folder (no `..`)")
		}
	}
	absolute, err := canonicalIDE(filepath.Join(root, rel))
	if errors.Is(err, fs.ErrNotExist) {
		if prospective := secretpaths.CanonicalizeProspective(filepath.Join(root, rel)); prospective != nil {
			absolute, err = *prospective, nil
		}
	}
	if err != nil || absolute == root || !within(absolute, root) {
		return "", invalid("`path` leaves the Scratches folder")
	}
	return filepath.Rel(root, absolute)
}

func listScratchFiles(ctx context.Context, root *os.Root, query string) ([]scratchMeta, error) {
	files := make([]scratchMeta, 0)
	capped := errors.New("scratch list limit")
	err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return checkCancel(ctx)
		}
		if err != nil {
			return nil
		}
		if path != "." && strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
				files = append(files, newScratchMeta(path, info))
			}
		}
		if len(files) >= 2000 {
			return capped
		}
		return nil
	})
	if err != nil && !errors.Is(err, capped) {
		return nil, err
	}
	filtered := files[:0]
	needle := strings.ToLower(strings.TrimSpace(query))
	for _, file := range files {
		if strings.Contains(strings.ToLower(file.Path), needle) {
			filtered = append(filtered, file)
		}
	}
	sort.Slice(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		if a.ModifiedAt == b.ModifiedAt {
			return a.Path < b.Path
		}
		return a.ModifiedAt > b.ModifiedAt
	})
	return filtered, nil
}

func readScratchFile(root *os.Root, rel, input string) (any, error) {
	info, err := root.Stat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return nil, core.Error{Kind: core.NotFound, Detail: "no scratch file `"+input+"`"}
	}
	if info.Size() > maxScratchFile {
		return nil, invalid("the file is larger than 5 MB")
	}
	file, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, scratchInternal("read", err)
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) || !actual.Mode().IsRegular() {
		return nil, core.Error{Kind: core.NotFound, Detail: "no scratch file `"+input+"`"}
	}
	data, err := io.ReadAll(io.LimitReader(file, maxScratchFile+1))
	if err != nil {
		return nil, scratchInternal("read", err)
	}
	if len(data) > maxScratchFile {
		return nil, invalid("the file is larger than 5 MB")
	}
	if !utf8.Valid(data) {
		return nil, invalid("not a text file (it is not valid UTF-8)")
	}
	return struct {
		scratchMeta
		Content string `json:"content"`
	}{newScratchMeta(rel, actual), string(data)}, nil
}

func scratchInternal(action string, err error) error {
	return core.Error{Kind: core.Internal, Detail: action + ": " + err.Error()}
}

func (h *handler) scratchHistoryProtection() *secretpaths.ProtectedSet {
	home, _ := h.o.Home()
	return secretpaths.NewProtectedSet(secretpaths.Env{Home: home, DataDir: h.o.DataDir, LogDir: h.o.LogDir})
}
