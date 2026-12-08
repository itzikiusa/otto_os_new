package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/mcp/ottoserver"
	"otto/internal/mcp/uibridge"
	"otto/internal/repodirectory"
	"otto/internal/secrets"
	"otto/internal/sessionmcp"
	"otto/internal/settings"
	"otto/internal/workspaces"
)

type composedMCPFixture struct {
	boot                   *bootFixture
	runtime                *mcpRuntime
	options                mcpHostOptions
	authority              *auth.Repo
	handler                http.Handler
	user, token, workspace string
}

func newComposedMCPFixture(t *testing.T) *composedMCPFixture {
	t.Helper()
	return newComposedMCPFixtureWithApprovalClock(t, nil)
}
func newComposedMCPFixtureWithApprovalClock(t *testing.T, clock ottoserver.ApprovalWaitClock) *composedMCPFixture {
	t.Helper()
	f := integrated(t, nil)
	user, token := seedAccount(t, f, "mcp-composed-root", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "private MCP", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.New(f.store).Put(context.Background(), "mcp_health_interval_secs", []byte("0")); err != nil {
		t.Fatal(err)
	}
	backend := httptest.NewServer(f.app.handler)
	t.Cleanup(backend.Close)
	authority := auth.WithCache(f.store, f.app.cache)
	policy := authRoutePolicy{store: f.store, grants: f.app.grants}
	agents, err := agentpolicy.New(agentpolicy.Options{Store: f.store, Events: f.app.eventBus, BootID: processBootID})
	if err != nil {
		t.Fatal(err)
	}
	// This is an actual successful recovery result, not an always-nil hook.
	restored, err := f.app.sessions.RestoreAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := uibridge.New(uibridge.Options{BootID: processBootID, BootRestore: func() *uibridge.BootRestore {
		return &uibridge.BootRestore{KeptRunning: uint64(restored.KeptRunning), Suspended: uint64(restored.Suspended)}
	}})
	if err != nil {
		t.Fatal(err)
	}
	home, ok := f.options.Home()
	if !ok {
		t.Fatal("private fixture HOME missing")
	}
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	repos, err := repodirectory.New(repodirectory.Options{Store: f.store, Sessions: f.app.sessions, Source: newDaemonRepoDirectorySource(context.Background(), f.store, env), LookupEnv: func(key string) (string, bool) {
		if key == "HOME" {
			return home, true
		}
		return "", false
	}})
	if err != nil {
		t.Fatal(err)
	}
	options := mcpHostOptions{ApprovalWaitClock: clock, Home: home, BaseURL: backend.URL, Version: "actual-composed-MCP", Environment: env,
		UIBridge: bridge, AgentPolicy: agents, Repositories: repos, Artifacts: designhall.NewStore(f.store), LegacyLaunchers: sessionmcp.NewLaunchers(sessionmcp.LauncherOptions{TempDir: filepath.Join(home, "mcp-launchers"), LookupEnv: capturedMCPLookup(env, home), Executable: func() (string, error) { return "", errors.New("private fixture helper unavailable") }}),
		Guard: func(r *http.Request, a auth.Context, template string) error {
			// Source POST exceptions reach the actual governed tool's own policy.
			if agentpolicy.ReadOnlyRouteAllowed(r.Method, template) {
				return nil
			}
			return policy.managedWrite(r, a)
		}}
	runtime, err := composeMCP(context.Background(), f.store, authority, policy, f.app.sessions, f.app.eventBus, secrets.NewFileStore(filepath.Join(t.TempDir(), "secrets")), options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.Close)
	return &composedMCPFixture{boot: f, runtime: runtime, options: options, authority: authority, handler: dispatchMCP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) }), runtime), user: user.ID, token: token, workspace: ws.ID}
}

func TestDaemonMCPCompositionRequiresActualSharedDependencies(t *testing.T) {
	f := newComposedMCPFixture(t)
	for _, strip := range []func(*mcpHostOptions){func(o *mcpHostOptions) { o.UIBridge = nil }, func(o *mcpHostOptions) { o.AgentPolicy = nil }, func(o *mcpHostOptions) { o.Repositories = nil }, func(o *mcpHostOptions) { o.Artifacts = nil }, func(o *mcpHostOptions) { o.LegacyLaunchers = nil }, func(o *mcpHostOptions) { o.Guard = nil }, func(o *mcpHostOptions) { o.BaseURL = "" }, func(o *mcpHostOptions) { o.Home = "" }} {
		o := f.options
		strip(&o)
		r, err := composeMCP(context.Background(), f.boot.store, f.authority, authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}, f.boot.app.sessions, f.boot.app.eventBus, secrets.NewFileStore(filepath.Join(t.TempDir(), "secrets")), o)
		if err == nil || r != nil {
			if r != nil {
				r.Close()
			}
			t.Fatal("incomplete composition accepted")
		}
	}
}

func TestDaemonMCPActualProtocolDiscoveryAndResourcePolicy(t *testing.T) {
	f := newComposedMCPFixture(t)
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if json.NewDecoder(r.Body).Decode(&message) != nil {
			t.Error("invalid actual MCP request")
			w.WriteHeader(400)
			return
		}
		if message.ID == nil {
			w.WriteHeader(202)
			return
		}
		calls.Add(1)
		var result any
		switch message.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "private-peer", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "fixture_read", "description": "Read a private fixture", "inputSchema": map[string]any{"type": "object"}, "annotations": map[string]any{"readOnlyHint": true}}}}
		case "ping":
			result = map[string]any{}
		default:
			t.Errorf("unexpected MCP method %q", message.Method)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result})
	}))
	defer peer.Close()
	path := "/api/v1/workspaces/" + f.workspace + "/mcp/servers"
	status(t, call(t, f.handler, "GET", path, "", "", nil), 401)
	body, _ := json.Marshal(map[string]any{"name": "private-protocol", "transport": "http", "url": peer.URL, "enabled": true})
	created := call(t, f.handler, "POST", path, string(body), f.token, nil)
	status(t, created, 200)
	var server mcp.ServerDetail
	if err := json.Unmarshal(created.Body.Bytes(), &server); err != nil || server.ID == "" {
		t.Fatal(err, created.Body.String())
	}
	discovered := call(t, f.handler, "POST", "/api/v1/mcp/servers/"+server.ID+"/discover", "", f.token, nil)
	status(t, discovered, 200)
	if !strings.Contains(discovered.Body.String(), "fixture_read") || calls.Load() < 2 || f.runtime.service.PooledClients() != 1 {
		t.Fatal("actual protocol discovery/pool missing", discovered.Body.String(), calls.Load())
	}
	status(t, call(t, f.handler, "HEAD", "/api/v1/mcp/servers/"+server.ID+"/tools", "", f.token, nil), 200)
	status(t, call(t, f.handler, "GET", "/api/v1/not-mcp", "", f.token, nil), 418)
	f.runtime.Close()
	if f.runtime.service.PooledClients() != 0 {
		t.Fatal("owned downstream pool retained")
	}
}

func TestDaemonMCPOutwardUsesActualAuthSelfCallAndAudit(t *testing.T) {
	f := newComposedMCPFixture(t)
	if err := settings.New(f.boot.store).Put(context.Background(), "mcp_otto_server_enabled", []byte("true")); err != nil {
		t.Fatal(err)
	}
	result := call(t, f.handler, "POST", "/api/v1/mcp/otto-tools/invoke", `{"tool":"otto.list_workspaces","arguments":{}}`, f.token, nil)
	status(t, result, 200)
	if !strings.Contains(result.Body.String(), `"executed":true`) || !strings.Contains(result.Body.String(), f.workspace) {
		t.Fatal("actual native endpoint not reached", result.Body.String())
	}
	var count int
	if err := f.boot.store.Reader.QueryRow(`SELECT COUNT(*) FROM mcp_call_log WHERE tool='otto.list_workspaces'`).Scan(&count); err != nil || count == 0 {
		t.Fatal("missing actual audit", count, err)
	}
	external, err := f.authority.IssueMCPToken(context.Background(), f.user, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/mcp/otto-server/enabled", "", external, nil), 200)
	status(t, call(t, f.handler, "GET", "/api/v1/mcp/servers/no-such-server", "", external, nil), 403)
	if err := f.authority.Revoke(context.Background(), external); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/mcp/otto-server/enabled", "", external, nil), 401)
}

type mcpBlockedBody struct {
	entered, unblock, gate chan struct{}
	readOnce, closeOnce    sync.Once
}

func (b *mcpBlockedBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.unblock
	return 0, context.Canceled
}
func (b *mcpBlockedBody) Close() error {
	b.closeOnce.Do(func() { close(b.unblock) })
	<-b.gate
	return nil
}

func TestDaemonMCPCloseOwnsBlockedExtractionCallbackAndBorrowsState(t *testing.T) {
	f := newComposedMCPFixture(t)
	body := &mcpBlockedBody{entered: make(chan struct{}), unblock: make(chan struct{}), gate: make(chan struct{})}
	request := httptest.NewRequest("POST", "/api/v1/mcp/http", body)
	request.Header.Set("Authorization", "Bearer "+f.token)
	request.Header.Set("Content-Type", "application/json")
	served, closed := make(chan struct{}), make(chan struct{})
	go func() { defer close(served); f.handler.ServeHTTP(httptest.NewRecorder(), request) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		close(body.gate)
		t.Fatal("actual extraction not reached")
	}
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-body.unblock:
	case <-time.After(3 * time.Second):
		close(body.gate)
		t.Fatal("read not interrupted")
	}
	select {
	case <-closed:
		t.Fatal("Close returned before callback join")
	default:
	}
	close(body.gate)
	for _, done := range []chan struct{}{served, closed} {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("owned HTTP shutdown not joined")
		}
	}
	if _, err := f.boot.store.Reader.Exec("SELECT 1"); err != nil {
		t.Fatal("borrowed state closed", err)
	}
	if _, err := f.boot.app.eventBus.Publish(events.McpApprovalChanged{Status: "pending"}); err != nil {
		t.Fatal("borrowed events closed", err)
	}
	status(t, call(t, f.handler, "POST", "/api/v1/mcp/http", "{", f.token, nil), 503)
}

func TestDaemonMCPSessionCompositionRequiresExplicitActualDaemonExecutable(t *testing.T) {
	f := integrated(t, nil)
	home := t.TempDir()
	path := filepath.Join(home, "explicit-ottod")
	if err := os.WriteFile(path, []byte("synthetic executable bytes never executed"), 0755); err != nil {
		t.Fatal(err)
	}
	o := mcpSessionOptions{Home: home, BaseURL: "http://127.0.0.1:18452", ToolsBinary: path, TempDir: t.TempDir(), Environment: []string{"HOME=" + home}}
	authority := auth.WithCache(f.store, f.app.cache)
	credentials := secrets.NewFileStore(filepath.Join(home, "secrets"))
	for _, bad := range []string{"", "ottod", filepath.Join(home, "missing")} {
		copy := o
		copy.ToolsBinary = bad
		if service, err := composeMCPSession(context.Background(), f.store, authority, credentials, copy); err == nil || service != nil {
			if service != nil {
				service.Close()
			}
			t.Fatal("implicit/missing helper accepted", bad)
		}
	}
	service, err := composeMCPSession(context.Background(), f.store, authority, credentials, o)
	if err != nil {
		t.Fatal(err)
	}
	service.Close() // Construction must not run that synthetic helper or activate a session.
	if _, err := os.Stat(filepath.Join(o.TempDir, "otto-mcp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("session activated in construction", err)
	}
}

func TestDaemonMCPSourceHealthSettingKindsAndDisable(t *testing.T) {
	for _, test := range []struct {
		raw  string
		want uint64
	}{{"", 300}, {"null", 300}, {" null ", 300}, {"0", 0}, {"1", 1}, {"300", 300}, {"1.0", 300}, {"1e0", 300}, {"-1", 300}, {"false", 300}, {`"1"`, 300}, {"18446744073709551615", ^uint64(0)}, {"18446744073709551616", 300}} {
		if got := mcpHealthInterval(json.RawMessage(test.raw)); got != test.want {
			t.Fatalf("raw=%q got=%d want=%d", test.raw, got, test.want)
		}
	}
}

func TestDaemonMCPHostHTTPActualWirePoolCloseAndHeadlessBudget(t *testing.T) {
	var connections, closed atomic.Int32
	peer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "*/*" || r.Header.Get("User-Agent") != "" || r.Header.Get("Accept-Encoding") != "" {
			t.Error("source client header defaults changed")
		}
		if r.URL.Path == "/held" {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return
		}
		io.WriteString(w, "private-peer")
	}))
	peer.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
		if state == http.StateClosed {
			closed.Add(1)
		}
	}
	peer.Start()
	defer peer.Close()
	lookup := func(string) (string, bool) { return "", false }
	client, cleanup, err := newMCPHostClient(context.Background(), lookup, time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if client.Timeout != 0 {
		t.Fatal("self-call global timeout installed")
	}
	for range 2 {
		response, err := client.Get(peer.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.Copy(io.Discard, response.Body); err != nil {
			response.Body.Close()
			t.Fatal(err)
		}
		response.Body.Close()
	}
	if connections.Load() != 1 {
		t.Fatal("self-call pool did not reuse actual TCP connection", connections.Load())
	}
	cleanup()
	deadline := time.Now().Add(3 * time.Second)
	for closed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if closed.Load() != 1 {
		t.Fatal("owned self-call idle connection not closed")
	}
	headless, closeHeadless, err := newMCPHostClient(context.Background(), lookup, 90*time.Second, 25*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer closeHeadless()
	_, err = headless.Get(peer.URL + "/held")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("actual command timeout lost", err)
	}
}
