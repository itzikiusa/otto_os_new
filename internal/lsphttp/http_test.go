package lsphttp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/lsp"
	"otto/internal/pty"
	"otto/internal/secretpaths"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeSessions struct {
	mu      sync.Mutex
	request sessionmanager.CreateRequest
	input   chan string
}

func (f *fakeSessions) Create(_ context.Context, w workspaces.Workspace, u string, r sessionmanager.CreateRequest, _ *pty.CommandSpec) (sessionmodel.Session, error) {
	f.mu.Lock()
	f.request = r
	f.mu.Unlock()
	return sessionmodel.Session{ID: "install", WorkspaceID: w.ID, CreatedBy: u, Kind: sessionmodel.Agent, Status: sessionmodel.Running, CreatedAt: chronotime.Now(), LastActiveAt: chronotime.Now(), Meta: []byte(`{}`)}, nil
}
func (f *fakeSessions) Input(_ context.Context, _ string, b []byte) error {
	f.input <- string(b)
	return nil
}

type fixture struct {
	h                           *Handler
	store                       *state.Store
	session                     *fakeSessions
	root, home, data, workspace string
	actor                       auth.Context
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	data, home, root := t.TempDir(), t.TempDir(), t.TempDir()
	s, e := state.Open(ctx, filepath.Join(data, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('u','u','x','U',1,'2026-01-01T00:00:00Z')`} {
		if _, e = s.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	w, e := workspaces.New(s).Create(ctx, "W", root, "u")
	if e != nil {
		t.Fatal(e)
	}
	p, e := lsp.NewPool(ctx, lsp.PoolOptions{Spawn: func(context.Context, lsp.PoolKey, string, []string) (lsp.ServerIO, error) {
		return lsp.ServerIO{}, core.Error{Kind: core.Internal, Detail: "fixture deliberately cannot spawn"}
	}})
	if e != nil {
		t.Fatal(e)
	}
	f := &fixture{store: s, root: root, home: home, data: data, workspace: w.ID, session: &fakeSessions{input: make(chan string, 8)}, actor: auth.Context{EffectiveUser: identity.User{ID: "u", IsRoot: true}}}
	zero := time.Duration(0)
	h, e := New(ctx, Options{Store: s, Registry: lsp.NewRegistry([]string{"PATH=" + t.TempDir()}), Pool: p, Sessions: f.session, DataDir: data, Protected: secretpaths.NewProtectedSet(secretpaths.Env{Home: home, DataDir: data}), Resolve: func(r *http.Request) (auth.Context, error) {
		if r.Header.Get("Authorization") == "" {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return f.actor, nil
	}, Authenticate: func(context.Context, string) (auth.Context, error) { return f.actor, nil }, Authorize: func(*http.Request, auth.Context) error { return nil }, InstallDelay: &zero})
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if e := h.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	return f
}
func call(h http.Handler, method, path, body string, authorized bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if authorized {
		r.Header.Set("Authorization", "Bearer fixture")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestLSPHTTPSourceCapabilitiesExemptAndAuthBefore405(t *testing.T) {
	f := setup(t)
	for _, method := range []string{"GET", "BREW"} {
		if w := call(f.h, method, "/api/v1/lsp/capabilities", "", false); w.Code != 401 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := call(f.h, "GET", "/api/v1/lsp/capabilities", "", true)
	if w.Code != 200 || strings.Count(w.Body.String(), `"lang":`) != 10 || !strings.Contains(w.Body.String(), `"install_command":null`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call(f.h, "BREW", "/api/v1/lsp/capabilities", "", true); w.Code != 405 {
		t.Fatal(w.Code)
	}
	for _, actor := range []auth.Context{{MCPOnly: true}, {Scope: &auth.SessionScope{}}} {
		f.actor = actor
		if w = call(f.h, "GET", "/api/v1/lsp/capabilities", "", true); w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
}
func TestLSPInstallSourceCasePositionPayloadDedupAndDelayedInput(t *testing.T) {
	f := setup(t)
	path := "/api/v1/workspaces/" + f.workspace + "/lsp/install"
	for _, body := range []string{`{"langs":["css","html","json","javascript","typescript"]}`, `[["css","html","json","javascript","typescript"]]`} {
		w := call(f.h, "POST", path, body, true)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		select {
		case text := <-f.session.input:
			if text != "npm install -g vscode-langservers-extracted; echo; npm install -g typescript-language-server\n" {
				t.Fatal(text)
			}
		case <-time.After(time.Second):
			t.Fatal("delayed input missing")
		}
	}
	for body, want := range map[string]int{`{"langs":["Go"]}`: 400, `{"langs":["java"]}`: 400, `{"langs":[]}`: 400, `{"langs":[null]}`: 422, `{"langs":[1]}`: 422, `{"langs":[],"langs":[]}`: 422, `{`: 400} {
		if w := call(f.h, "POST", path, body, true); w.Code != want {
			t.Fatal(body, w.Code, w.Body.String())
		}
	}
	f.session.mu.Lock()
	r := f.session.request
	f.session.mu.Unlock()
	if r.Kind != sessionmodel.Agent || r.Provider == nil || *r.Provider != "shell" || r.Title == nil || *r.Title != "Install language servers" || r.CWD != nil {
		t.Fatal(r)
	}
}
func TestSourceLSPRootMembershipReposScratchAndCredentialDenial(t *testing.T) {
	f := setup(t)
	f.actor.EffectiveUser.IsRoot = false
	if _, e := workspaces.New(f.store).Create(context.Background(), "Empty source root", "", "u"); e != nil {
		t.Fatal(e)
	}
	root := f.root
	sub := filepath.Join(root, "sub")
	os.Mkdir(sub, 0700)
	for _, p := range []string{root, sub} {
		ok, e := f.h.rootVisible(context.Background(), f.actor.EffectiveUser, p)
		if e != nil || !ok {
			t.Fatal(p, ok, e)
		}
	}
	evil := root + "-evil"
	os.Mkdir(evil, 0700)
	defer os.Remove(evil)
	if ok, _ := f.h.rootVisible(context.Background(), f.actor.EffectiveUser, evil); ok {
		t.Fatal("stringprefix accepted")
	}
	outside := t.TempDir()
	_, e := f.store.Writer.Exec(`INSERT INTO repos(id,workspace_id,name,path,created_at)VALUES('repo',?,'Repo',?,'2026-01-01T00:00:00Z')`, f.workspace, outside)
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := f.h.rootVisible(context.Background(), f.actor.EffectiveUser, outside); !ok || e != nil {
		t.Fatal("registered external repo refused", ok, e)
	}
	secret := filepath.Join(f.home, ".ssh")
	os.Mkdir(secret, 0700)
	if e := f.h.authorizeRoot(context.Background(), f.actor.EffectiveUser, secret); e == nil {
		t.Fatal("credential folder admitted")
	}
	if _, e = f.store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('scratch','Scratch',?,'2026-01-01T00:00:00Z')`, f.home); e != nil {
		t.Fatal(e)
	}
	if ok, _ := f.h.rootVisible(context.Background(), f.actor.EffectiveUser, f.home); !ok {
		t.Fatal("scratch exact denied")
	}
	if ok, _ := f.h.rootVisible(context.Background(), f.actor.EffectiveUser, filepath.Join(f.home, "ordinary")); ok {
		t.Fatal("scratch descendants admitted")
	}
}
func TestLSPCloseCancelsAcceptedBodyAndDeferredInstallWithoutTouchingStore(t *testing.T) {
	f := setup(t)
	hour := time.Hour
	f.h.o.InstallDelay = &hour
	path := "/api/v1/workspaces/" + f.workspace + "/lsp/install"
	w := call(f.h, "POST", path, `{"langs":["go"]}`, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	reader, writer := io.Pipe()
	defer writer.Close()
	r := httptest.NewRequest("POST", path, nil)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer fixture")
	r.Body = reader
	done := make(chan struct{})
	go func() { defer close(done); f.h.ServeHTTP(httptest.NewRecorder(), r) }()
	if _, e := writer.Write([]byte("{")); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if e := f.h.Close(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("body not joined")
	}
	select {
	case <-f.session.input:
		t.Fatal("deferred install escaped Close")
	default:
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	if w = call(f.h, "GET", "/api/v1/lsp/capabilities", "", true); w.Code != 503 {
		t.Fatal("late request", w.Code)
	}
}
func TestLSPParentCancellationInterruptsAcceptedBody(t *testing.T) {
	f := setup(t)
	reader, writer := io.Pipe()
	defer writer.Close()
	r := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.workspace+"/lsp/install", nil)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer fixture")
	r.Body = reader
	done := make(chan struct{})
	go func() { defer close(done); f.h.ServeHTTP(httptest.NewRecorder(), r) }()
	if _, e := writer.Write([]byte("{")); e != nil {
		t.Fatal(e)
	}
	f.h.cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		reader.Close()
		<-done
		t.Fatal("component lifetime did not interrupt owned body")
	}
}
func TestLSPRootSourceOwnedSessionWorkAreaException(t *testing.T) {
	f := setup(t)
	f.actor.EffectiveUser.IsRoot = false
	area := filepath.Join(f.data, "personal")
	cwd := filepath.Join(area, "owner")
	sub := filepath.Join(cwd, "src")
	os.MkdirAll(sub, 0700)
	if _, e := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at)VALUES('session',?,'agent','fixture','Private','idle',?,'u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, f.workspace, cwd); e != nil {
		t.Fatal(e)
	}
	if e := f.h.authorizeRoot(context.Background(), f.actor.EffectiveUser, sub); e != nil {
		t.Fatal("own session workroot refused", e)
	}
	if e := f.h.authorizeRoot(context.Background(), f.actor.EffectiveUser, area); e == nil {
		t.Fatal("whole work area admitted")
	}
	if _, e := f.store.Writer.Exec(`UPDATE sessions SET archived=1 WHERE id='session'`); e != nil {
		t.Fatal(e)
	}
	if e := f.h.authorizeRoot(context.Background(), f.actor.EffectiveUser, sub); e == nil {
		t.Fatal("archived session still grants root")
	}
}
func TestLSPInstallSourceUnknownCaseOptionalBodyAndUTF8Extraction(t *testing.T) {
	f := setup(t)
	path := "/api/v1/workspaces/" + f.workspace + "/lsp/install"
	for _, body := range []string{`{"Langs":[]}`, `{"langs":null}`, `{}`} {
		w := call(f.h, "POST", path, body, true)
		if w.Code != 200 {
			t.Fatal(body, w.Code, w.Body.String())
		}
		select {
		case input := <-f.session.input:
			if !strings.Contains(input, "go install golang.org/x/tools/gopls@latest") || !strings.Contains(input, "rustup component add rust-analyzer") {
				t.Fatal("default registry install selection lost", input)
			}
		case <-time.After(time.Second):
			t.Fatal("input missing")
		}
	}
	r := httptest.NewRequest("POST", path, strings.NewReader("not json"))
	r.Header.Set("Authorization", "Bearer fixture")
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal("Option<Json> source contenttype", w.Code, w.Body.String())
	}
	<-f.session.input
	path = "/api/v1/workspaces/%FF/lsp/install"
	if w := call(f.h, "POST", path, `{}`, true); w.Code != 400 || !strings.Contains(w.Body.String(), "Invalid UTF-8") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call(f.h, "BREW", path, `{`, false); w.Code != 401 {
		t.Fatal("methodfallback extracted path beforeauth", w.Code)
	}
	if w := call(f.h, "BREW", path, `{`, true); w.Code != 405 {
		t.Fatal("methodfallback extracted path", w.Code)
	}
}
func TestSourceLSPRootParentAndSymlinkedWorkspaceCases(t *testing.T) {
	f := setup(t)
	user := f.actor.EffectiveUser
	user.IsRoot = false
	if ok, _ := f.h.rootVisible(context.Background(), user, filepath.Dir(f.root)); ok {
		t.Fatal("parent is not inside")
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if e := os.Symlink(f.root, alias); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id=?`, alias, f.workspace); e != nil {
		t.Fatal(e)
	}
	if ok, e := f.h.rootVisible(context.Background(), user, f.root); e != nil || !ok {
		t.Fatal("symlinked workspace root lost", ok, e)
	}
	for _, p := range []string{filepath.Join(f.home, ".ssh"), filepath.Join(f.home, ".ssh", "keys")} {
		if e := f.h.authorizeRoot(context.Background(), user, p); e == nil {
			t.Fatal("source credential deny lost", p)
		}
	}
	if e := f.h.authorizeRoot(context.Background(), user, f.root); e != nil {
		t.Fatal("plain member root refused", e)
	}
}
func TestLSPSourceExistingRelativeRootCanonicalizesAbsolute(t *testing.T) {
	f := setup(t)
	f.actor.EffectiveUser.IsRoot = false
	cwd, e := os.Getwd()
	if e != nil {
		t.Fatal(e)
	}
	relative, e := filepath.Rel(cwd, f.root)
	if e != nil {
		t.Fatal(e)
	}
	want, e := filepath.EvalSymlinks(f.root)
	if e != nil {
		t.Fatal(e)
	}
	want, e = filepath.Abs(want)
	if e != nil {
		t.Fatal(e)
	}
	if got := canonical(relative); got != want {
		t.Fatal("source canonicalize must produce absolute root", relative, got, want)
	}
	path := "/ws/lsp?lang=Go&root=" + url.QueryEscape(relative)
	if w := preflight(f.h, path, "otto-bearer, token"); w.Code != 400 || !strings.Contains(w.Body.String(), "unknown language: 'Go'") {
		t.Fatal("relative member root denied before source language resolution", w.Code, w.Body.String())
	}
}
func TestLSPSourceOwnSessionWorkRootRechecksBoundResourceAndCurrentUser(t *testing.T) {
	f := setup(t)
	f.actor.EffectiveUser.IsRoot = false
	cwd := filepath.Join(f.data, "personal", "bound")
	os.MkdirAll(cwd, 0700)
	if _, e := f.store.Writer.Exec(`UPDATE users SET is_root=0 WHERE id='u'`); e != nil {
		t.Fatal(e)
	}
	for _, meta := range []string{`{"k8s":{"cluster_id":"missing","mode":"exec"}}`, `{"aws":{"account_id":"missing","operation":"shell"}}`, `{"source":"db_assist","connection_id":"missing"}`} {
		if _, e := f.store.Writer.Exec(`DELETE FROM sessions WHERE id='bound'`); e != nil {
			t.Fatal(e)
		}
		if _, e := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json)VALUES('bound',?,'agent','fixture','Private','idle',?,'u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z',?)`, f.workspace, cwd, meta); e != nil {
			t.Fatal(e)
		}
		if e := f.h.authorizeRoot(context.Background(), f.actor.EffectiveUser, cwd); e == nil {
			t.Fatal("source resource session gate bypassed", meta)
		}
	}
}
func TestLSPSourceBlankScratchRootNeverGrantsDaemonCWD(t *testing.T) {
	f := setup(t)
	u := f.actor.EffectiveUser
	u.IsRoot = false
	cwd, e := os.Getwd()
	if e != nil {
		t.Fatal(e)
	}
	cwd = canonical(cwd)
	for _, root := range []string{"", " \t"} {
		if _, e = f.store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('scratch','Scratch',?,'2026-01-01T00:00:00Z') ON CONFLICT(id) DO UPDATE SET root_path=excluded.root_path`, root); e != nil {
			t.Fatal(e)
		}
		if ok, e := f.h.rootVisible(context.Background(), u, cwd); e != nil || ok {
			t.Fatal("source blank scratch root granted daemon cwd", root, ok, e)
		}
	}
}
