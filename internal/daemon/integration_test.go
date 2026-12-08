package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/authhttp"
	"otto/internal/connectionruntime"
	"otto/internal/hostguard"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/modelcatalog"
	"otto/internal/settings"
	"otto/internal/sshplan"
	"otto/internal/state"
)

type fixtureToolDetector struct{}

func (fixtureToolDetector) Detect(_ context.Context, name, program string) meta.ToolStatus {
	return meta.ToolStatus{Name: name, Found: true}
}

func fixtureBootOptions() BootOptions {
	return BootOptions{
		Environment: []string{}, // Private fixtures never inherit real provider/credential roots.
		ModelCatalog: &modelcatalog.Options{
			FetchText: func(context.Context, string) (string, error) {
				return "", errors.New("private fixture forbids catalog fetch")
			},
			Probe: func(context.Context) ([]modelcatalog.Pair, error) {
				return nil, errors.New("private fixture forbids catalog CLI")
			},
			Wait: func(ctx context.Context, _ time.Duration) bool { <-ctx.Done(); return false },
		},
		Home: func() (string, bool) { return "/isolated/test-home", true },
		ProbeExecutor: connectionruntime.ExecutorFunc(func(context.Context, sshplan.CommandSpec, []byte) (connectionruntime.Output, error) {
			return connectionruntime.Output{ExitCode: 7, Stderr: []byte("isolated test executor")}, nil
		}),
		Version: "integration-build", ToolDetector: fixtureToolDetector{}, AuthLimits: authhttp.NewLimits(time.Now),
		HostOptions: hostguard.Options{LookupEnv: func(string) string { return "" }, LocalHostname: func(context.Context) (string, error) { return "fixture-mac", nil }},
		ProviderHost: meta.Host{LookupEnv: func(name string) (string, bool) {
			if name == "HOME" {
				return "/isolated/test-home", true
			}
			if name == "SHELL" {
				return "/bin/sh", true
			}
			return "", false
		}, ResolvesOnPath: func(string) bool { return false }},
	}
}

type bootFixture struct {
	app     *application
	store   *state.Store
	options BootOptions
}

func integrated(t *testing.T, configure func(*state.Store, *BootOptions)) *bootFixture {
	t.Helper()
	ctx := context.Background()
	// Clone only the immutable fully migrated empty schema. Clone reopens via
	// production state.Open; each app retains independent rows, WAL, locks and
	// runtime dependencies. Fresh boot/security/migration fixtures are separate.
	store, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	options := privateFixtureFacts(t)
	// Direct handler fixtures still need an actual reserved callback port for
	// generated assistant scripts; never silently use the installed daemon.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	options.apiOrigin = "http://" + listener.Addr().String()
	if configure != nil {
		configure(store, &options)
	}
	if options.Kubernetes == nil {
		options.Kubernetes = privateKubernetesAdapters(t, options.Home)
	}
	if options.Usage == nil {
		options.Usage = privateUsageAdapters(options.Home)
	}
	app, err := newApplication(ctx, store, options)
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close(); _ = store.Close() })
	return &bootFixture{app, store, options}
}

func call(t *testing.T, handler http.Handler, method, path, body, token string, configure func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Host = "localhost"
	request.RemoteAddr = "127.0.0.1:32123"
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if configure != nil {
		configure(request)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, request)
	return w
}
func status(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("HTTP %d want %d: %s", w.Code, want, w.Body.String())
	}
}
func jsonBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err, w.Body.String())
	}
	return v
}
func seedAccount(t *testing.T, f *bootFixture, name string, root bool) (identity.User, string) {
	t.Helper()
	user, err := identity.New(f.store).Create(context.Background(), name, "not-used-in-this-test", name, root)
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.New(f.store).Issue(context.Background(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return user, token
}

func TestIntegratedOnboardingLoginMeTokenRevocationAndMeta(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	handler := f.app.handler
	w := call(t, handler, "GET", "/api/v1/meta", "", "", nil)
	status(t, w, 200)
	if meta := jsonBody(t, w); meta["needs_onboarding"] != true || meta["version"] != "integration-build" || len(meta["providers"].([]any)) != 4 {
		t.Fatal(meta)
	}
	w = call(t, handler, "POST", "/api/v1/onboarding/root", `{"password":"temporary integration password","display_name":"Root Display"}`, "", nil)
	status(t, w, 200)
	login := jsonBody(t, w)
	token := login["token"].(string)
	user := login["user"].(map[string]any)
	if user["username"] != "root" || user["display_name"] != "Root Display" || user["is_root"] != true || strings.Contains(w.Body.String(), "hash") {
		t.Fatal(user)
	}
	status(t, call(t, handler, "POST", "/api/v1/onboarding/root", `{"password":"temporary integration password"}`, "", nil), 409)
	w = call(t, handler, "GET", "/api/v1/auth/me", "", token, nil)
	status(t, w, 200)
	if me := jsonBody(t, w); me["impersonating"] != false || me["user"].(map[string]any)["id"] != user["id"] || me["real_user"].(map[string]any)["id"] != user["id"] {
		t.Fatal(me)
	}
	w = call(t, handler, "GET", "/api/v1/meta", "", "", nil)
	status(t, w, 200)
	if redacted := jsonBody(t, w); redacted["needs_onboarding"] != false || len(redacted["tools"].([]any)) != 0 {
		t.Fatal(redacted)
	}
	w = call(t, handler, "GET", "/api/v1/meta", "", token, nil)
	status(t, w, 200)
	if len(jsonBody(t, w)["tools"].([]any)) == 0 {
		t.Fatal("full token did not reveal actual probe service")
	}
	w = call(t, handler, "POST", "/api/v1/auth/tokens", `{"label":" integration token "}`, token, nil)
	status(t, w, 200)
	pat := jsonBody(t, w)
	patToken := pat["token"].(string)
	patID := pat["info"].(map[string]any)["id"].(string)
	status(t, call(t, handler, "GET", "/api/v1/auth/me", "", patToken, nil), 200)
	status(t, call(t, handler, "DELETE", "/api/v1/auth/tokens/"+patID, "", token, nil), 204)
	status(t, call(t, handler, "GET", "/api/v1/auth/me", "", patToken, nil), 401)
	w = call(t, handler, "POST", "/api/v1/auth/login", `{"username":"root","password":"temporary integration password"}`, "", nil)
	status(t, w, 200)
	secondToken := jsonBody(t, w)["token"].(string)
	status(t, call(t, handler, "POST", "/api/v1/auth/logout", "", secondToken, nil), 204)
	status(t, call(t, handler, "GET", "/api/v1/auth/me", "", secondToken, nil), 401)
	entries, err := audit.New(f.store).List(context.Background(), audit.AuditLogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]bool{}
	for _, entry := range entries {
		actions[entry.Action] = true
		if entry.Detail != nil && strings.Contains(string(*entry.Detail), "temporary integration password") {
			t.Fatal("audit contains password")
		}
	}
	for _, action := range []string{"login.success", "token.mint", "token.revoke"} {
		if !actions[action] {
			t.Fatalf("missing persisted audit %s: %+v", action, entries)
		}
	}
}

func TestIntegratedGuardCORSAndTrustedClientAuditStamp(t *testing.T) {
	t.Parallel()
	f := integrated(t, func(store *state.Store, options *BootOptions) {
		err := settings.New(store).Put(context.Background(), "share_base_url", json.RawMessage(`"https://share.fixture.example"`))
		if err != nil {
			t.Fatal(err)
		}
	})
	_, _ = seedAccount(t, f, "known", false)
	bad := call(t, f.app.handler, "GET", "/api/v1/health", "", "", func(r *http.Request) { r.Host = "evil.example" })
	status(t, bad, 421)
	if jsonBody(t, bad)["code"] != "bad_host" {
		t.Fatal(bad.Body.String())
	}
	preflight := call(t, f.app.handler, "OPTIONS", "/api/v1/auth/me", "", "", func(r *http.Request) { r.Host = "evil.example"; r.Header.Set("Origin", "https://evil.example") })
	status(t, preflight, 200)
	if preflight.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("untrusted preflight origin granted")
	}
	allowed := call(t, f.app.handler, "GET", "/api/v1/health", "", "", func(r *http.Request) { r.Header.Set("Origin", "http://localhost:5173") })
	status(t, allowed, 200)
	if allowed.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatal(allowed.Header())
	}
	w := call(t, f.app.handler, "POST", "/api/v1/auth/login", `{"username":"unknown","password":"wrong-password"}`, "", func(r *http.Request) {
		r.Host = "share.fixture.example"
		r.Header.Set("CF-Connecting-IP", "203.0.113.77")
		r.Header.Set("X-Forwarded-For", "198.51.100.99")
	})
	status(t, w, 401)
	entries, err := audit.New(f.store).List(context.Background(), audit.AuditLogQuery{})
	if err != nil || len(entries) != 1 || entries[0].IP == nil || *entries[0].IP != "203.0.113.77" {
		t.Fatalf("trusted stamp audit=%+v %v", entries, err)
	}
	w = call(t, f.app.handler, "POST", "/api/v1/auth/login", `{"username":"unknown2","password":"wrong-password"}`, "", func(r *http.Request) {
		r.Host = "share.fixture.example"
		r.RemoteAddr = "198.51.100.4:32123"
		r.Header.Set("CF-Connecting-IP", "203.0.113.77")
	})
	status(t, w, 401)
	entries, err = audit.New(f.store).List(context.Background(), audit.AuditLogQuery{})
	if err != nil || entries[0].IP == nil || *entries[0].IP != "198.51.100.4" {
		t.Fatalf("remote header was trusted: %+v %v", entries, err)
	}
}

func TestIntegratedFeatureAndCredentialBoundariesUseSharedState(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	ctx := context.Background()
	person, token := seedAccount(t, f, "person", false)
	root, rootToken := seedAccount(t, f, "root-owner", true)
	status(t, call(t, f.app.handler, "GET", "/api/v1/auth/me", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", "/api/v1/users", "", token, nil), 403)
	if err := f.app.grants.SetGrants(ctx, person.ID, []access.Grant{{Feature: access.Users, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/users", "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", "/api/v1/users", `{"username":"denied","password":"temporary password"}`, token, nil), 403)
	if err := f.app.grants.SetGrants(ctx, person.ID, nil); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/users", "", token, nil), 403)
	status(t, call(t, f.app.handler, "GET", "/api/v1/users", "", rootToken, nil), 200)
	share, _, err := auth.New(f.store).IssueShareToken(ctx, root.ID, "S", auth.Viewer, 3600, nil)
	if err != nil {
		t.Fatal(err)
	}
	mcp, err := auth.New(f.store).IssueMCPToken(ctx, root.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, credential := range []string{share, mcp} {
		status(t, call(t, f.app.handler, "GET", "/api/v1/auth/me", "", credential, nil), 403)
		w := call(t, f.app.handler, "GET", "/api/v1/meta", "", credential, nil)
		status(t, w, 200)
		if len(jsonBody(t, w)["tools"].([]any)) != 0 {
			t.Fatal("capability token exposed meta")
		}
	}
	if _, err := f.store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES ('w','W','/tmp','2026-01-01T00:00:00Z'); INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES ('S','w','agent','claude','S','exited','/tmp',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','{"read_only":true}')`, root.ID); err != nil {
		t.Fatal(err)
	}
	managed, _, err := auth.New(f.store).IssueSessionAPIToken(ctx, root.ID, "S")
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/auth/tokens", `{}`, managed, nil), 403)
	status(t, call(t, f.app.handler, "POST", "/api/v1/auth/logout", "", managed, nil), 403)
}

func TestIntegratedSettingsAdapterPreservesNumbersNullAndRegistryConfig(t *testing.T) {
	t.Parallel()
	f := integrated(t, func(store *state.Store, options *BootOptions) {
		values := map[string]json.RawMessage{"providers": json.RawMessage(`{"custom":{"cmd":"/isolated/custom","model_args":["-m","{model}"]}}`), "disabled_providers": json.RawMessage(`["agy"]`), "agent_skip_permissions": json.RawMessage(`false`), "network_listener": json.RawMessage(`{"enabled":true}`), "default_provider": json.RawMessage(`"custom"`), "large": json.RawMessage(`{"value":9007199254740993}`), "null": json.RawMessage(`null`)}
		if err := settings.New(store).PutMany(context.Background(), values); err != nil {
			t.Fatal(err)
		}
	})
	adapter := decodedSettings{repo: settings.New(f.store)}
	value, present, err := adapter.GetSetting(context.Background(), "large")
	if err != nil || !present || value.(map[string]any)["value"].(json.Number).String() != "9007199254740993" {
		t.Fatalf("numeric adapter=%v %v %v", value, present, err)
	}
	value, present, err = adapter.GetSetting(context.Background(), "null")
	if err != nil || !present || value != nil {
		t.Fatal("present null lost", value, present, err)
	}
	_, present, err = adapter.GetSetting(context.Background(), "absent")
	if err != nil || present {
		t.Fatal("absence lost")
	}
	w := call(t, f.app.handler, "GET", "/api/v1/meta", "", "", nil)
	status(t, w, 200)
	got := jsonBody(t, w)
	if got["network_listener"] != true || got["default_provider"] != "custom" || got["model_flags"].(map[string]any)["custom"] != true {
		t.Fatal(got)
	}
	for _, name := range got["providers"].([]any) {
		if name == "agy" {
			t.Fatal("disabled provider visible")
		}
	}
}

func TestIntegratedAuditIsBestEffortAndMissingVerifiedSenderErrors(t *testing.T) {
	var logs bytes.Buffer
	f := integrated(t, func(store *state.Store, options *BootOptions) {
		options.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	})
	ctx := context.Background()
	owner, token := seedAccount(t, f, "owner", true)
	if _, err := f.store.Writer.Exec("CREATE TRIGGER reject_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT,'test audit unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	w := call(t, f.app.handler, "POST", "/api/v1/auth/tokens", `{"label":"test"}`, token, nil)
	status(t, w, 200)
	if !strings.Contains(logs.String(), "best-effort") || !strings.Contains(logs.String(), "token.mint") {
		t.Fatal("audit persistence failure not warned", logs.String())
	}
	if strings.Contains(logs.String(), jsonBody(t, w)["token"].(string)) {
		t.Fatal("audit warning leaked bearer")
	}
	share, _, _, err := auth.New(f.store).IssueShareOTPToken(ctx, owner.ID, "S", auth.Viewer, 3600, nil, "locked@example.com")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"token": share})
	w = call(t, f.app.handler, "POST", "/api/v1/share/extend", string(body), "", nil)
	// The full app now owns the actual OTP mailer. Source share.rs resolves the
	// owner's verified sender after extending and returns Invalid when absent.
	status(t, w, 400)
	got := jsonBody(t, w)
	if got["code"] != "invalid" || got["message"] != "invalid: set up a verified email sender first (Settings → Sharing) before creating an OTP share" {
		t.Fatal("missing verified sender response changed", w.Body.String())
	}
}

func TestIntegratedStrictMethodsHeadAndUnknownFeaturesRemain404(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	for _, test := range []struct {
		method, path string
		code         int
		allow        string
	}{
		{"GET", "/api/v1/workflows", 404, ""}, {"GET", "/api/v1/meta/", 404, ""}, {"GET", "/api/v1/META", 404, ""}, {"GET", "/ws/term/unavailable", 401, ""},
		{"GET", "/api/v1/onboarding/root", 405, "POST"}, {"POST", "/api/v1/meta", 405, "GET,HEAD"}, {"PUT", "/api/v1/auth/tokens", 405, "GET,HEAD,POST"}, {"GET", "/api/v1/auth/tokens/id", 405, "DELETE"},
	} {
		w := call(t, f.app.handler, test.method, test.path, "", "", nil)
		status(t, w, test.code)
		if w.Header().Get("Allow") != test.allow || w.Header().Get("Location") != "" {
			t.Fatalf("method headers %s %s %v", test.method, test.path, w.Header())
		}
	}
	w := call(t, f.app.handler, "HEAD", "/api/v1/meta", "", "", nil)
	status(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal("meta HEAD representation", w.Header(), w.Body.String())
	}
}

func TestRunInstallsOwnedServicesAndPersistsAfterRestart(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	options := privateFixtureBootOptions(t)
	startOwned := func() (*Server, context.CancelFunc, <-chan error) {
		s, err := NewWithOptions(cfg, options)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx); close(done) }()
		select {
		case <-s.Ready():
		case err := <-done:
			cancel()
			t.Fatalf("owned boot: %v", err)
		case <-time.After(10 * time.Second):
			cancel()
			t.Fatal("owned boot timeout")
		}
		return s, cancel, done
	}
	s, cancel, done := startOwned()
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	request, err := http.NewRequest("POST", "http://"+s.Address()+"/api/v1/onboarding/root", strings.NewReader(`{"password":"temporary restart password"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 {
		cancel()
		t.Fatalf("owned onboarding %d %s", response.StatusCode, raw)
	}
	stop(t, cancel, done)
	s, cancel, done = startOwned()
	defer stop(t, cancel, done)
	response, err = client.Get("http://" + s.Address() + "/api/v1/meta")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(response.Body)
	response.Body.Close()
	var result map[string]any
	_ = json.Unmarshal(raw, &result)
	if response.StatusCode != 200 || result["needs_onboarding"] != false {
		t.Fatalf("persisted root not owned on reopen: %d %s", response.StatusCode, raw)
	}
}
