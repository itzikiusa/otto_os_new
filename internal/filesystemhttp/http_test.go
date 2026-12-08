package filesystemhttp

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
)

func fixture(t *testing.T, root bool) (http.Handler, string) {
	t.Helper()
	home := t.TempDir()
	h, e := New(Options{Home: func() (string, bool) { return home, true }, DataDir: filepath.Join(home, "owned-state"), Resolve: func(*http.Request) (auth.Context, error) {
		u := identity.User{ID: "fixture", IsRoot: root}
		return auth.Context{RealUser: u, EffectiveUser: u}, nil
	}, Authorize: func(*http.Request, auth.Context) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	return h, home
}
func request(t *testing.T, h http.Handler, kind, path, extra string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/fs/"+kind+"?path="+url.QueryEscape(path)+extra, nil))
	return w
}
func decoded(t *testing.T, w *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	if w.Code != status {
		t.Fatalf("%d want%d: %s", w.Code, status, w.Body.String())
	}
	var v map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestBrowseStatPathsSymlinksSortingAndHiddenEntries(t *testing.T) {
	h, home := fixture(t, true)
	for _, name := range []string{"zeta", "Alpha", ".hidden", ".git"} {
		if e := os.Mkdir(filepath.Join(home, name), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(home, "Bravo.txt"), []byte("fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(filepath.Join(home, "Alpha"), filepath.Join(home, "directory-link")); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(filepath.Join(home, "missing"), filepath.Join(home, "broken")); e != nil {
		t.Fatal(e)
	}
	v := decoded(t, request(t, h, "browse", "~", "&files=true"), 200)
	entries := v["entries"].([]any)
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != ".git,.hidden,Alpha,directory-link,zeta,Bravo.txt" || v["is_git_repo"] != true {
		t.Fatal(v)
	}
	canonical, _ := filepath.EvalSymlinks(home)
	if v["path"] != canonical {
		t.Fatal(v)
	}
	v = decoded(t, request(t, h, "stat", filepath.Join(home, "directory-link"), ""), 200)
	if v["is_dir"] != true || v["path"] != filepath.Join(canonical, "Alpha") {
		t.Fatal(v)
	}
	v = decoded(t, request(t, h, "stat", filepath.Join(home, "Bravo.txt"), ""), 200)
	if v["is_dir"] != false {
		t.Fatal(v)
	}
	decoded(t, request(t, h, "stat", filepath.Join(home, "missing"), ""), 404)
	decoded(t, request(t, h, "stat", "  ", ""), 400)
	decoded(t, request(t, h, "browse", "~other/x", ""), 400)
	w := request(t, h, "browse", home, "&files=1")
	if w.Code != 400 || w.Body.String() != "Failed to deserialize query string: files: provided string was not `true` or `false`" {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestReadBoundedBinaryLanguageAndNonregular(t *testing.T) {
	h, home := fixture(t, true)
	path := filepath.Join(home, "file.TS")
	for _, tc := range []struct {
		data      []byte
		truncated bool
		content   string
	}{{[]byte("hello"), false, "hello"}, {[]byte("x\x00binary"), true, ""}, {[]byte(strings.Repeat("x", 400*1024+9)), true, strings.Repeat("x", 400*1024)}} {
		if e := os.WriteFile(path, tc.data, 0600); e != nil {
			t.Fatal(e)
		}
		v := decoded(t, request(t, h, "read", path, ""), 200)
		if v["truncated"] != tc.truncated || v["content"] != tc.content || v["language"] != "typescript" {
			t.Fatal("bounded file result differs")
		}
	}
	decoded(t, request(t, h, "read", home, ""), 400)
	// macOS sockaddr_un has a small path bound; keep the real socket fixture
	// outside testing's long per-test directory while retaining private ownership.
	socketDir, e := os.MkdirTemp("/tmp", "otto-fs-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socket := filepath.Join(socketDir, "socket")
	listener, e := net.Listen("unix", socket)
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	decoded(t, request(t, h, "read", socket, ""), 400)
}
func TestNonrootSecretPathsKeepOSPermissionsOutsideWorkspace(t *testing.T) {
	h, home := fixture(t, false)
	for _, name := range []string{".env", "server.PEM", ".zsh_history", "notes.txt"} {
		path := filepath.Join(home, name)
		if e := os.WriteFile(path, []byte("synthetic fixture"), 0600); e != nil {
			t.Fatal(e)
		}
		want := 403
		if name == "notes.txt" {
			want = 200
		}
		decoded(t, request(t, h, "read", path, ""), want)
	}
	if e := os.MkdirAll(filepath.Join(home, ".ssh"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(home, "innocent")); e != nil {
		t.Fatal(e)
	}
	decoded(t, request(t, h, "browse", filepath.Join(home, "innocent"), ""), 403)
	decoded(t, request(t, h, "browse", home, "&files=true"), 200)
	if e := os.Mkdir(filepath.Join(home, "owned-state"), 0700); e != nil {
		t.Fatal(e)
	}
	decoded(t, request(t, h, "stat", filepath.Join(home, "owned-state"), ""), 403)
}
func TestFilesystemAdmissionRetainedUntilBlockingWorkerFinishes(t *testing.T) {
	pool := make(chan struct{}, 1)
	started, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, e := filesystemWork(ctx, pool, time.Second, func(context.Context) (any, error) { close(started); <-release; return nil, nil })
		done <- e
	}()
	<-started
	cancel()
	<-done
	_, e := filesystemWork(context.Background(), pool, time.Second, func(context.Context) (any, error) { return nil, nil })
	if e == nil {
		t.Fatal("canceled blocking job released capacity")
	}
	close(release)
}

func TestEmptyReadPathDoesNotResolveProcessWorkingDirectory(t *testing.T) {
	h, _ := fixture(t, true)
	decoded(t, request(t, h, "read", "", ""), 404)
}

func TestBrowseInvalidUTF8NameUsesRustReplacement(t *testing.T) {
	// APFS refuses invalid UTF8 names before listing; exercise the shared path
	// display contract with synthetic OS bytes, without weakening the assertion.
	rawName := string([]byte{0xff, 0xff})
	if got := displayPath(rawName); got != "\ufffd\ufffd" {
		t.Fatalf("name replacement %q", got)
	}
	if got := displayPath("/synthetic/" + rawName); got != "/synthetic/\ufffd\ufffd" {
		t.Fatalf("path replacement %q", got)
	}
	for _, tc := range []struct {
		raw  []byte
		want string
	}{{[]byte{0xe2, 0x82}, "\ufffd"}, {[]byte{0xe2, 0x82, 'A'}, "\ufffdA"}, {[]byte{0xed, 0xa0, 0x80}, "\ufffd\ufffd\ufffd"}} {
		if got := displayPath(string(tc.raw)); got != tc.want {
			t.Fatalf("%x => %q want %q", tc.raw, got, tc.want)
		}
	}
}

func TestFilesystemTimeoutUsesSourceUpstreamAndRetainsPermit(t *testing.T) {
	pool := make(chan struct{}, 1)
	release := make(chan struct{})
	_, e := filesystemWork(context.Background(), pool, time.Millisecond, func(context.Context) (any, error) { <-release; return nil, nil })
	status, problem := core.AsProblem(e)
	if status != 502 || problem.Code != "upstream" || !strings.Contains(problem.Message, "Filesystem access timed out") {
		t.Fatal(status, problem)
	}
	_, e = filesystemWork(context.Background(), pool, time.Second, func(context.Context) (any, error) { return nil, nil })
	status, _ = core.AsProblem(e)
	if status != 409 {
		t.Fatal("timed-out worker released permit", status)
	}
	close(release)
}

func TestProtectedPathFirmlinksDefaultDataAndCredentialSuffixes(t *testing.T) {
	h, home := fixture(t, false)
	// deny takes an already canonical path, exactly like source
	// non_root_canonical_denied. macOS TempDir may use /var's symlink spelling.
	var e error
	home, e = canonical(home)
	if e != nil {
		t.Fatal(e)
	}
	guard := h.(*handler)
	for _, path := range []string{filepath.Join(home, "Library/Application Support/Otto/otto.db"), filepath.Join(home, "Library/Logs/Otto/daemon.log"), filepath.Join(home, ".codex/auth.json"), "/System/Volumes/Data/private/etc/hosts"} {
		if e := guard.deny(path); e == nil {
			t.Fatal("protected path accepted", path)
		}
		if !strings.HasPrefix(path, "/System/Volumes/Data/") {
			if e := guard.deny("/System/Volumes/Data" + path); e == nil {
				t.Fatal("firmlink spelling accepted", path)
			}
		}
	}
	for _, suffix := range []string{".pem", ".key", ".pfx", ".p12", ".keystore"} {
		if e := guard.deny(filepath.Join(home, "server"+suffix)); e == nil {
			t.Fatal(suffix)
		}
	}
	if e := guard.deny(filepath.Join(home, "Documents/notes.md")); e != nil {
		t.Fatal(e)
	}
}

func TestFullUnicodeLowercaseBrowseSort(t *testing.T) {
	// Rust String::to_lowercase expands dotted capital I and applies the
	// contextual final-sigma rule; simple Unicode lowercase is insufficient.
	if got := browseSortKey("İa"); got != "i\u0307a" {
		t.Fatalf("dotted I key %q", got)
	}
	if got := browseSortKey("ΟΣ"); got != "ος" {
		t.Fatalf("final sigma key %q", got)
	}
	if !(browseSortKey("iz") < browseSortKey("İa")) {
		t.Fatal("Rust lexical key ordering changed")
	}
}

func TestPercentDecoderOnlyConsumesHexDigitPairs(t *testing.T) {
	for _, tc := range []struct{ encoded, want string }{{"%+F", "% F"}, {"%2F", "/"}, {"%ff%ff", "\ufffd\ufffd"}, {"%G0", "%G0"}, {"%", "%"}, {"a+b", "a b"}} {
		if got := queryDecode(tc.encoded); got != tc.want {
			t.Fatalf("%q =>%q want%q", tc.encoded, got, tc.want)
		}
	}
}

func TestBrowseUsesDirectoryEntryTypeWithoutRequiringChildSearchPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("OS root bypasses permission fixtures, matching source permission-test condition")
	}
	h, home := fixture(t, true)
	dir := filepath.Join(home, "list-only")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("synthetic fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(dir, 0400); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	w := request(t, h, "browse", dir, "&files=true")
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	v := decoded(t, w, 200)
	entries := v["entries"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["name"] != "notes.txt" {
		t.Fatal("directory type metadata was lost by an unnecessary child stat", v)
	}
}
