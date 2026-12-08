package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/accountsrepo"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type providerAccountFixture struct {
	boot               *bootFixture
	runtime            *providerAccountsRuntime
	handler            http.Handler
	user, token, proof string
}

func newProviderAccountFixture(t *testing.T) *providerAccountFixture {
	t.Helper()
	dir := t.TempDir()
	proof := filepath.Join(dir, "private-provider-invocations")
	program := filepath.Join(dir, "private-provider")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + proof + "'\ncase \"$*\" in\n *status*) printf '{\"loggedIn\":true,\"private\":\"never-return-provider-output\"}';;\n *) printf 'private-login-ready\\n'; read private_input;;\nesac\n"
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(store *state.Store, options *BootOptions) {
		raw, _ := json.Marshal(map[string]any{"claude": map[string]any{"cmd": program, "args": []string{}}, "codex": map[string]any{"cmd": program, "args": []string{}}})
		if err := settings.New(store).Put(context.Background(), "providers", raw); err != nil {
			t.Fatal(err)
		}
	})
	user, token := seedAccount(t, f, "private-provider-owner", false)
	runtime, err := composeProviderAccounts(context.Background(), f.store, auth.WithCache(f.store, f.app.cache), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.sessions, f.options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	handler := dispatchProviderAccounts(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) }), runtime)
	return &providerAccountFixture{f, runtime, handler, user.ID, token, proof}
}
func (f *providerAccountFixture) create(t *testing.T) accountsrepo.ProviderAccount {
	t.Helper()
	w := call(t, f.handler, "POST", "/api/v1/auth/provider-accounts", `{"provider":"claude","label":"  Private subscription  "}`, f.token, nil)
	status(t, w, 200)
	var account accountsrepo.ProviderAccount
	if err := json.Unmarshal(w.Body.Bytes(), &account); err != nil || account.ID == "" || account.Label != "Private subscription" {
		t.Fatal("actual account metadata", err)
	}
	return account
}
func TestDaemonProviderAccountsRealOwnerHomeStatusCacheAndLoginPTY(t *testing.T) {
	if os.Getenv("OTTO_PROVIDER_ACCOUNTS_TEST_PROCESS") != "1" {
		t.Skip("root-owned private provider subprocess acceptance; set OTTO_PROVIDER_ACCOUNTS_TEST_PROCESS=1")
	}
	f := newProviderAccountFixture(t)
	account := f.create(t)
	dir, err := ownedStateDirectory(context.Background(), f.boot.store)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "provider-accounts", account.ID)
	if info, err := os.Stat(home); err != nil || !info.IsDir() {
		t.Fatal("account home missing", err)
	}
	for _, method := range []string{"GET", "HEAD"} {
		w := call(t, f.handler, method, "/api/v1/auth/provider-accounts/"+account.ID+"/status", "", f.token, nil)
		status(t, w, 200)
		if method == "GET" && w.Body.String() != `{"signed_in":true}` {
			t.Fatal("status exposed provider data", w.Body.String())
		}
	}
	raw, err := os.ReadFile(f.proof)
	if err != nil || strings.Count(string(raw), "auth status") != 1 {
		t.Fatal("shared status cache not retained", err)
	}
	_, other := seedAccount(t, f.boot, "private-other-owner", false)
	status(t, call(t, f.handler, "GET", "/api/v1/auth/provider-accounts/"+account.ID+"/status", "", other, nil), 404)
	workspace, err := workspaces.New(f.boot.store).Create(context.Background(), "private subscription login", t.TempDir(), f.user)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"workspace_id": workspace.ID})
	w := call(t, f.handler, "POST", "/api/v1/auth/provider-accounts/"+account.ID+"/login", string(body), f.token, nil)
	status(t, w, 200)
	var session sessionmodel.Session
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil || session.ID == "" || session.Kind != sessionmodel.Connection || session.Provider != "shell" || session.CWD != home {
		t.Fatal("source login connection", err, session.Kind)
	}
	defer f.boot.app.sessions.KillSession(context.Background(), session.ID)
	if string(session.Meta) == "null" || !strings.Contains(string(session.Meta), `"source":"provider-login"`) || strings.Contains(string(session.Meta), "mcp") {
		t.Fatal("login session overlay", string(session.Meta))
	}
	status(t, call(t, f.handler, "GET", "/api/v1/auth/provider-accounts/"+account.ID+"/status", "", f.token, nil), 200)
	raw, err = os.ReadFile(f.proof)
	if err != nil || strings.Count(string(raw), "auth status") != 2 {
		t.Fatal("login failed to invalidate status", err)
	}
	status(t, call(t, f.handler, "POST", "/api/v1/auth/provider-accounts", `{"provider":"claude","label":"Private subscription"}`, f.token, nil), 409)
}
func TestDaemonProviderAccountsFeatureExemptStrictExtractionManagedAndPathOrder(t *testing.T) {
	f := newProviderAccountFixture(t)
	account := f.create(t)
	status(t, call(t, f.handler, "GET", "/api/v1/auth/provider-accounts", "", "", nil), 401)
	status(t, call(t, f.handler, "HEAD", "/api/v1/auth/provider-accounts", "", f.token, nil), 200)
	status(t, call(t, f.handler, "POST", "/api/v1/auth/provider-accounts", `{"Provider":"claude","label":"x"}`, f.token, nil), 422)
	status(t, call(t, f.handler, "POST", "/api/v1/auth/provider-accounts", `{"provider":"claude","provider":"codex","label":"x"}`, f.token, nil), 422)
	invalidPath := call(t, f.handler, "GET", "/api/v1/auth/provider-accounts/%FF/status", "", f.token, nil)
	status(t, invalidPath, 400)
	if invalidPath.Body.String() != "Invalid URL: Invalid UTF-8 in `id`" {
		t.Fatal("source named Path<String> UTF8 rejection", invalidPath.Body.String())
	}
	workspace, err := workspaces.New(f.boot.store).Create(context.Background(), "managed subscription", t.TempDir(), f.user)
	if err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: workspace.ID, Kind: sessionmodel.Agent, Provider: "shell", Title: "private subscription", CWD: t.TempDir(), CreatedBy: f.user, Meta: json.RawMessage(`{"read_only":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.WithCache(f.boot.store, f.boot.app.cache)
	root, _ := seedAccount(t, f.boot, "private-provider-impersonator", true)
	impersonated, err := tokens.IssueImpersonationToken(context.Background(), root.ID, f.user, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/auth/provider-accounts", "", impersonated, nil), 200)
	status(t, call(t, f.handler, "POST", "/api/v1/auth/provider-accounts", "{", impersonated, nil), 400)
	status(t, call(t, f.handler, "POST", "/api/v1/auth/provider-accounts", `{"provider":"codex","label":"impersonated"}`, impersonated, nil), 403)
	status(t, call(t, f.handler, "POST", "/api/v1/auth/provider-accounts/"+account.ID+"/login", `{"workspace_id":"missing"}`, impersonated, nil), 403)
	managed, _, err := tokens.IssueSessionAPIToken(context.Background(), f.user, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "POST", "/api/v1/auth/provider-accounts", "{", managed, nil), 403)
	if _, err = f.boot.app.sessions.UpdateMeta(context.Background(), row.ID, json.RawMessage(`{"read_only":false}`)); err != nil {
		t.Fatal(err)
	}
	// Source does not add human-only classification to subscription profiles.
	status(t, call(t, f.handler, "POST", "/api/v1/auth/provider-accounts", `{"provider":"codex","label":"managed owned"}`, managed, nil), 200)
	share, _, err := tokens.IssueShareToken(context.Background(), f.user, row.ID, auth.Viewer, 3600, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/auth/provider-accounts", "", share, nil), 403)
	restricted, err := tokens.IssueMCPToken(context.Background(), f.user, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/auth/provider-accounts/%FF/status", "", restricted, nil), 403)
	status(t, call(t, f.handler, "POST", "/api/v1/auth/provider-accounts/"+account.ID+"/login", `{"workspace_id":"missing"}`, f.token, nil), 403)
	status(t, call(t, f.handler, "DELETE", "/api/v1/auth/provider-accounts", "", f.token, nil), 405)
	status(t, call(t, f.handler, "GET", "/api/v1/auth/provider-accounts/x/unsupported", "", f.token, nil), 418)
}
func TestDaemonProviderAccountsCloseJoinsOriginalBody(t *testing.T) {
	f := newProviderAccountFixture(t)
	body := &snipsBlockedBody{entered: make(chan struct{}), unblock: make(chan struct{}), gate: make(chan struct{})}
	request := httptest.NewRequest("POST", "/api/v1/auth/provider-accounts", body)
	request.Host = "localhost"
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+f.token)
	done := make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(httptest.NewRecorder(), request) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		close(body.gate)
		t.Fatal("body not admitted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := f.runtime.Close(ctx); err == nil {
		close(body.gate)
		t.Fatal("callback not joined")
	}
	close(body.gate)
	if err := f.runtime.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-done
	if body.closes.Load() != 1 {
		t.Fatal("original body close count", body.closes.Load())
	}
	if err := f.boot.store.Reader.Ping(); err != nil {
		t.Fatal("borrowed state closed", err)
	}
}

func TestDaemonProviderAccountsRealStatusChildCanceledAndReapedBeforeClose(t *testing.T) {
	if os.Getenv("OTTO_PROVIDER_ACCOUNTS_TEST_PROCESS") != "1" {
		t.Skip("root-owned private provider subprocess acceptance; set OTTO_PROVIDER_ACCOUNTS_TEST_PROCESS=1")
	}
	f := newProviderAccountFixture(t)
	account := f.create(t)
	pidPath := filepath.Join(filepath.Dir(f.proof), "status-pid")
	program := filepath.Join(filepath.Dir(f.proof), "private-provider")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho $$ > '"+pidPath+"'\nexec /bin/sleep 120\n"), 0700); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "/api/v1/auth/provider-accounts/"+account.ID+"/status", nil)
	request.Host = "localhost"
	request.Header.Set("Authorization", "Bearer "+f.token)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(response, request) }()
	var pid int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(pidPath)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		if pid > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pid <= 0 {
		t.Fatal("private child not started")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := f.runtime.Close(ctx); err != nil {
		t.Fatal("child join failed", err)
	}
	<-done
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatal("provider direct child retained or identity inconclusive", err)
	}
	if strings.Contains(response.Body.String(), "status-pid") {
		t.Fatal("provider command details exposed")
	}
	if err := f.boot.store.Reader.Ping(); err != nil {
		t.Fatal("borrowed state closed", err)
	}
}
