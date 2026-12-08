package mcphttp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/ottoserver"
	"otto/internal/mcp/selfcall"
	"otto/internal/mcp/uibridge"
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

// This joins the real governed runtime to the existing human-only approvals
// HTTP handler. The absent broadcast engine returns its actual native404;
// approval is not represented by a fake UI acknowledgement or backend success.
func TestGovernedRuntimeActualHumanApprovalHTTPAuthorityAndReplay(t *testing.T) {
	t.Parallel()
	base := newFixture(t)
	ctx := context.Background()
	if _, e := base.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('runtime-session','ws','agent','shell','Runtime fixture','idle','/outside','editor','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	authority := auth.New(base.store)
	managed, _, e := authority.IssueSessionAPIToken(ctx, "editor", "runtime-session")
	if e != nil {
		t.Fatal(e)
	}
	credential, e := authority.Authenticate(ctx, managed)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	resolve := func(r *http.Request) (auth.Context, error) {
		return authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}
	native, e := workspacehttp.New(workspacehttp.Options{Repo: workspaces.New(base.store), Resolve: resolve, Policy: workspacehttp.NewPolicy(base.store, func(r *http.Request, _ auth.Context, _ string) error { return r.Context().Err() }), Home: func() (string, bool) { return t.TempDir(), true }})
	if e != nil {
		t.Fatal(e)
	}
	backend := httptest.NewServer(native)
	t.Cleanup(backend.Close)
	cache, e := selfcall.New(ctx, selfcall.Options{Store: base.store, Auth: authority})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(cache.Close)
	pool, e := sourcehttp.New(sourcehttp.ConnectionFactory(&http.Transport{DisableCompression: true}), sourcehttp.Options{IdleTimeout: time.Minute})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(pool.CloseIdleConnections)
	client := &http.Client{Transport: pool, CheckRedirect: netguard.SourceRedirectPolicy}
	sessions := sessionsrepo.New(base.store)
	refs, e := agentrefs.NewService(agentrefs.Options{Cache: cache, Client: client, BaseURL: backend.URL, Sessions: sessions})
	if e != nil {
		t.Fatal(e)
	}
	executor, e := selfcall.NewExecutor(selfcall.ExecutorOptions{Cache: cache, Client: client, BaseURL: backend.URL})
	if e != nil {
		t.Fatal(e)
	}
	policy, e := agentpolicy.New(agentpolicy.Options{Store: base.store, Events: bus, BootID: "http-runtime-fixture"})
	if e != nil {
		t.Fatal(e)
	}
	bridge, e := uibridge.New(uibridge.Options{BootID: "http-runtime-fixture", BootRestore: func() *uibridge.BootRestore { return &uibridge.BootRestore{} }})
	if e != nil {
		t.Fatal(e)
	}
	ui, e := uibridge.NewRunService(uibridge.RunOptions{Bridge: bridge, Sessions: sessions, Refs: refs, Auth: authority, Events: bus, BaseURL: backend.URL, NewHeadlessClient: func(time.Duration) (*http.Client, func(), error) {
		return nil, nil, errors.New("unused headless fixture capability")
	}})
	if e != nil {
		t.Fatal(e)
	}
	repositories, e := repodirectory.New(repodirectory.Options{Store: base.store, Sessions: sessions, LookupEnv: func(string) (string, bool) { return "", false }})
	if e != nil {
		t.Fatal(e)
	}
	runtime, e := ottoserver.NewRuntime(ctx, ottoserver.RuntimeOptions{Store: base.store, Events: bus, Sessions: sessions, AgentPolicy: policy, References: refs, UI: ui, SelfCalls: executor, Repositories: repositories, Artifacts: designhall.NewStore(base.store)})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runtime.Close)
	for key, raw := range map[string]string{"mcp_otto_server_enabled": "true", "mcp_otto_server_tools": `["broadcast_message"]`} {
		if e := settings.New(base.store).Put(ctx, key, []byte(raw)); e != nil {
			t.Fatal(e)
		}
	}
	args, e := orderedjson.Decode([]byte(`{"workspace_id":"ws","text":"synthetic"}`))
	if e != nil {
		t.Fatal(e)
	}
	pending, e := runtime.Invoke(ctx, credential, "otto.broadcast_message", args, false, nil)
	if e != nil {
		t.Fatal(e)
	}
	object := pending.(*orderedjson.Object)
	decision, _ := object.Get("decision")
	id, _ := object.Get("approval_id")
	if decision != "pending_approval" {
		t.Fatal("no actual human approval card created")
	}
	server := httptest.NewServer(base.handler)
	t.Cleanup(server.Close)
	post := func(token string) int {
		t.Helper()
		request, e := http.NewRequest("POST", server.URL+"/api/v1/mcp/approvals/"+id.(string)+"/decide", strings.NewReader(`{"approved":true}`))
		if e != nil {
			t.Fatal(e)
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response, e := server.Client().Do(request)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		io.Copy(io.Discard, response.Body)
		return response.StatusCode
	}
	for label, token := range map[string]string{"managed": managed, "viewer": base.tokens["viewer"], "outsider": base.tokens["outsider"]} {
		if status := post(token); status != 403 {
			t.Fatalf("%s decision authority: got%d", label, status)
		}
	}
	if status := post(base.tokens["editor"]); status != 200 {
		t.Fatal("owner's signed-in human approval rejected", status)
	}
	value, e := runtime.Invoke(ctx, credential, "otto.broadcast_message", args, false, nil)
	if e != nil {
		t.Fatal(e)
	}
	result := value.(*orderedjson.Object)
	decision, _ = result.Get("decision")
	executed, _ := result.Get("executed")
	if decision != "error" || executed != true {
		t.Fatal("human-approved call did not reach actual native authority")
	}
	value, e = runtime.Invoke(ctx, credential, "otto.broadcast_message", args, false, nil)
	if e != nil {
		t.Fatal(e)
	}
	next, _ := value.(*orderedjson.Object).Get("approval_id")
	if next == id {
		t.Fatal("consumed approval replayed as reusable permission")
	}
}
