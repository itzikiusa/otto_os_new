package mcphttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/ottoserver"
	"otto/internal/mcp/selfcall"
	"otto/internal/mcp/uibridge"
	"otto/internal/mcprepo"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/repodirectory"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/sourcehttp"
	"otto/internal/workspacehttp"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

type outwardFixture struct {
	*fixture
	handler    *OutwardHandler
	authority  *auth.Repo
	bus        *events.Bus
	runtime    *ottoserver.Runtime
	guardCalls int
}

type outwardFixtureTransport func(*http.Request) (*http.Response, error)

func (transport outwardFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func newOutwardFixture(t *testing.T) *outwardFixture {
	t.Helper()
	return newOutwardFixtureWithNativeClient(t, nil)
}

func newOutwardFixtureNoNetwork(t *testing.T) *outwardFixture {
	t.Helper()
	client := &http.Client{Transport: outwardFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		t.Error("metadata/control request attempted native provider work")
		return nil, errors.New("fixture has no native provider")
	})}
	return newOutwardFixtureWithNativeClient(t, client)
}

func newOutwardFixtureWithNativeClient(t *testing.T, client *http.Client) *outwardFixture {
	t.Helper()
	f := &outwardFixture{fixture: newFixture(t)}
	ctx := context.Background()
	authCache := auth.NewCache(true)
	t.Cleanup(authCache.Close)
	f.authority = auth.WithCache(f.store, authCache)
	var err error
	f.bus, err = events.NewBus(64)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.bus.Close)
	resolve := func(r *http.Request) (auth.Context, error) {
		return f.authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}
	cache, err := selfcall.New(ctx, selfcall.Options{Store: f.store, Auth: f.authority})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cache.Close)
	base := "http://fixture.invalid"
	if client == nil {
		native, err := workspacehttp.New(workspacehttp.Options{Repo: workspaces.New(f.store), Resolve: resolve, Policy: workspacehttp.NewPolicy(f.store, func(r *http.Request, _ auth.Context, _ string) error { return r.Context().Err() }), Home: func() (string, bool) { return t.TempDir(), true }})
		if err != nil {
			t.Fatal(err)
		}
		peer := httptest.NewServer(native)
		t.Cleanup(peer.Close)
		pool, err := sourcehttp.New(sourcehttp.ConnectionFactory(&http.Transport{DisableCompression: true}), sourcehttp.Options{IdleTimeout: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.CloseIdleConnections)
		client = &http.Client{Transport: pool, CheckRedirect: netguard.SourceRedirectPolicy}
		base = peer.URL
	}
	sessions := sessionsrepo.New(f.store)
	refs, err := agentrefs.NewService(agentrefs.Options{Cache: cache, Client: client, BaseURL: base, Sessions: sessions})
	if err != nil {
		t.Fatal(err)
	}
	exec, err := selfcall.NewExecutor(selfcall.ExecutorOptions{Cache: cache, Client: client, BaseURL: base})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := agentpolicy.New(agentpolicy.Options{Store: f.store, Events: f.bus, BootID: "outward-http-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := uibridge.New(uibridge.Options{BootID: "outward-http-fixture", BootRestore: func() *uibridge.BootRestore { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ui, err := uibridge.NewRunService(uibridge.RunOptions{Bridge: bridge, Sessions: sessions, Refs: refs, Auth: f.authority, Events: f.bus, BaseURL: base, NewHeadlessClient: func(time.Duration) (*http.Client, func(), error) {
		return nil, nil, errors.New("unused source headless capability")
	}})
	if err != nil {
		t.Fatal(err)
	}
	repos, err := repodirectory.New(repodirectory.Options{Store: f.store, Sessions: sessions, Source: repodirectory.NewNeutralRepoSource(), LookupEnv: func(string) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	f.runtime, err = ottoserver.NewRuntime(ctx, ottoserver.RuntimeOptions{Store: f.store, Events: f.bus, Sessions: sessions, AgentPolicy: policy, References: refs, UI: ui, SelfCalls: exec, Repositories: repos, Artifacts: designhall.NewStore(f.store)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.runtime.Close)
	f.handler, err = NewOutward(OutwardOptions{Store: f.store, Auth: f.authority, Grants: access.NewGrantsRepo(f.store), Runtime: f.runtime, Service: f.fixture.handler.options.Service, Sessions: sessions, Events: f.bus, Resolve: resolve, Guard: func(r *http.Request, _ auth.Context, _ string) error { f.guardCalls++; return r.Context().Err() }, Version: "actual-fixture-version"})
	if err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *outwardFixture) send(t *testing.T, token, method, path, body, media string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "http://fixture"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}
func TestOutwardInvokeActualRuntimeAndSourceExtraction(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	if _, err := NewOutward(OutwardOptions{}); err == nil {
		t.Fatal("missing actual dependencies accepted")
	}
	for _, test := range []struct {
		raw, media string
		status     int
		contains   string
	}{
		{`{"tool":"unknown_fixture_tool","arguments":{"z":1,"a":2}}`, "application/json", 200, "denied"},
		{`{"tool":"unknown_fixture_tool"}`, "application/json", 200, "denied"},
		{`{"tool":"unknown_fixture_tool","wait_seconds":-1}`, "application/json", 422, "u64"},
		{`{"tool":3}`, "application/json", 422, "string"},
		{`{"tool":"unknown_fixture_tool"}`, "text/plain", 415, "Content-Type"},
		{`{"tool":`, "application/json", 400, "Failed to parse"},
	} {
		w := f.send(t, f.tokens["root"], "POST", "/api/v1/mcp/otto-tools/invoke", test.raw, test.media)
		if w.Code != test.status || !strings.Contains(w.Body.String(), test.contains) {
			t.Fatalf("got%d %s", w.Code, w.Body.String())
		}
	}
	// The actual runtime's logged source object order must survive HTTP extraction.
	var raw string
	if err := f.store.Reader.QueryRow(`SELECT args_redacted_json FROM mcp_call_log WHERE tool='unknown_fixture_tool' ORDER BY rowid LIMIT 1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw != `{"z":1,"a":2}` {
		t.Fatalf("source args changed: %s", raw)
	}
}
func TestOutwardCredentialRestrictedExactSourcePatterns(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	// viewer has only mcp:view: its restricted credential must bypass mcp:edit
	// only on source-approved patterns, with actual runtime scope still active.
	token, _, err := f.authority.IssueMCPTokenWithScope(ctx, "viewer", nil, auth.MCPScope{Tools: &[]string{}, AllowWrites: false})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/api/v1/mcp/otto-tools/invoke", `{"tool":"list_repos"}`, 200},
		{"POST", "/api/v1/mcp/http", `{"id":1,"method":"ping"}`, 200},
		{"GET", "/api/v1/mcp/http", "", 405},
		{"HEAD", "/api/v1/mcp/http", "", 403},
		{"PATCH", "/api/v1/mcp/http", "", 405},
	} {
		w := f.send(t, token, test.method, test.path, test.body, "application/json")
		if w.Code != test.status {
			t.Fatalf("%s %s got%d %s", test.method, test.path, w.Code, w.Body.String())
		}
	}
	if f.guardCalls != 3 {
		t.Fatalf("independent source-aware request guard calls=%d", f.guardCalls)
	}
	for _, test := range []struct {
		method, path string
		want         bool
	}{
		{"POST", "/api/v1/mcp/otto-tools/invoke", true}, {"GET", "/api/v1/mcp/otto-server", true}, {"GET", "/api/v1/mcp/otto-server/enabled", true}, {"POST", "/api/v1/mcp/tool-calls", true}, {"GET", "/api/v1/mcp/http", true}, {"POST", "/api/v1/mcp/http", true},
		{"HEAD", "/api/v1/mcp/http", false}, {"POST", "/api/v1/mcp/tokens", false}, {"GET", "/api/v1/mcp/gateway/tools", false}, {"PATCH", "/api/v1/mcp/otto-server", false}, {"GET", "/api/v1/mcp/otto-server/", false},
	} {
		if got := MCPRestrictedRouteAllowed(test.method, test.path); got != test.want {
			t.Fatalf("%s %s=%t", test.method, test.path, got)
		}
	}
}
func TestMCPHTTPRawBodyAndProfileNarrowing(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	if err := settings.New(f.store).Put(ctx, "mcp_otto_server_tools", []byte(`["query_db_readonly","create_pr","search_issues"]`)); err != nil {
		t.Fatal(err)
	}
	req := func(path, raw string) *httptest.ResponseRecorder {
		return f.send(t, f.tokens["root"], "POST", path, raw, "text/plain")
	}
	for _, test := range []struct {
		raw      string
		status   int
		contains string
	}{
		{`{`, 400, `-32700`}, {`7`, 200, `-32600`}, {`[]`, 200, "empty batch"}, {`{"method":"tools/call","params":{"name":"broadcast_message"}}`, 202, ""}, {`[{"method":"ping"},{"id":3,"method":"ping"}]`, 200, `"id":3`}, {`{"id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`, 200, "actual-fixture-version"},
	} {
		w := req("/api/v1/mcp/http", test.raw)
		if w.Code != test.status || !strings.Contains(w.Body.String(), test.contains) {
			t.Fatalf("got%d %s", w.Code, w.Body.String())
		}
	}
	var count int
	if err := f.store.Reader.QueryRow(`SELECT count(*) FROM mcp_call_log`).Scan(&count); err != nil || count != 0 {
		t.Fatal("notification executed", count, err)
	}
	rows, err := mcprepo.NewProfiles(f.store).List(ctx)
	if err != nil || len(rows) == 0 {
		t.Fatal(err)
	}
	// Built-in database profile source narrows independently of ordinary grants.
	w := req("/api/v1/mcp/http?profile=database", `{"id":1,"method":"tools/list"}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), `"name":"otto.create_pr"`) || !strings.Contains(w.Body.String(), `"name":"otto.query_db_readonly"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req("/api/v1/mcp/http?profile=database", `{"id":2,"method":"tools/call","params":{"name":"otto.create_pr"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "isError\":true") || !strings.Contains(w.Body.String(), "Database") {
		t.Fatal(w.Code, w.Body.String())
	}
	// HashMap query uses last value, unlike typed management duplicate rejection.
	w = req("/api/v1/mcp/http?profile=database&profile=full", `{"id":1,"method":"tools/list"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"otto.create_pr"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	// No profile and empty/unknown requested profile resolve actual default.
	for _, q := range []string{"", "?profile=", "?profile=unknown-profile"} {
		w = req("/api/v1/mcp/http"+q, `{"id":1,"method":"tools/list"}`)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"otto.create_pr"`) {
			t.Fatal(q, w.Code, w.Body.String())
		}
	}

	w = req("/api/v1/mcp/http?profile=database,issues", `{"id":1,"method":"tools/list"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"otto.query_db_readonly"`) || !strings.Contains(w.Body.String(), `"name":"otto.search_issues"`) || strings.Contains(w.Body.String(), `"name":"otto.create_pr"`) {
		t.Fatal("profile union changed", w.Code, w.Body.String())
	}
	profileRepo := mcprepo.NewProfiles(f.store)
	if _, err := profileRepo.SetDefault(ctx, "database"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"?profile=", "?profile=unknown-profile"} {
		w = req("/api/v1/mcp/http"+q, `{"id":1,"method":"tools/list"}`)
		if w.Code != 200 || strings.Contains(w.Body.String(), `"name":"otto.create_pr"`) || !strings.Contains(w.Body.String(), `"name":"otto.query_db_readonly"`) {
			t.Fatal("live default profile ignored", q, w.Code, w.Body.String())
		}
	}
	w = req("/api/v1/mcp/http", `{"id":1,"method":"tools/list"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"otto.create_pr"`) {
		t.Fatal("absent profile unexpectedly default-narrowed", w.Code, w.Body.String())
	}
	owner := "root"
	custom, err := profileRepo.Create(ctx, mcp.ProfileFields{Name: "Custom fixture", Groups: []string{"git"}}, &owner)
	if err != nil {
		t.Fatal(err)
	}
	w = req("/api/v1/mcp/http?profile="+custom.ID, `{"id":1,"method":"tools/list"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"otto.create_pr"`) || strings.Contains(w.Body.String(), `"name":"otto.query_db_readonly"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err = profileRepo.Delete(ctx, custom.ID); err != nil {
		t.Fatal(err)
	}
	w = req("/api/v1/mcp/http?profile="+custom.ID, `{"id":1,"method":"tools/list"}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), `"name":"otto.create_pr"`) || !strings.Contains(w.Body.String(), `"name":"otto.query_db_readonly"`) {
		t.Fatal("deleted profile stale or widened", w.Code, w.Body.String())
	}
	if err := f.store.Reader.QueryRow(`SELECT count(*) FROM mcp_call_log`).Scan(&count); err != nil || count != 0 {
		t.Fatal("profile-refused/notification calls reached governed execution", count, err)
	}
	// Parsing once preserves source Value kinds and insertion order.
	if _, err = orderedjson.Decode([]byte(w.Body.String())); err != nil {
		t.Fatal(err)
	}
	if err = settings.New(f.store).Put(ctx, "mcp_otto_server_enabled", []byte("false")); err != nil {
		t.Fatal(err)
	}
}

func TestOutwardLegacyUIGrantOnlyAndRPCBodyLimit(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	if _, err := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES('ui-session','ws','agent','shell','synthetic','idle','/outside','editor','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','{"ui_control":{"enabled":true}}')`); err != nil {
		t.Fatal(err)
	}
	token, _, err := f.authority.IssueSessionAPIToken(ctx, "editor", "ui-session")
	if err != nil {
		t.Fatal(err)
	}
	// Actual enabled grant prevents waiting; no UI document is fabricated.
	// Only the legacy wrapper adds current grant state to the actual envelope.
	w := f.send(t, token, "POST", "/api/v1/mcp/otto-tools/invoke", `{"tool":"otto.ui_state"}`, "application/json")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ui_granted":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.send(t, token, "POST", "/api/v1/mcp/http", `{"id":1,"method":"tools/call","params":{"name":"otto.ui_state"}}`, "application/json")
	if w.Code != 200 || strings.Contains(w.Body.String(), "ui_granted") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.send(t, f.tokens["root"], "POST", "/api/v1/mcp/http", strings.Repeat(" ", 2*1024*1024+1), "")
	if w.Code != 413 || !strings.Contains(w.Body.String(), "length limit exceeded") {
		t.Fatal(w.Code, w.Body.String())
	}
}
