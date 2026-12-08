package mcphttp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/mcp/uibridge"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"strings"
	"sync"
	"testing"
	"time"
)

type uiFixture struct {
	base      *fixture
	bridge    *uibridge.Bridge
	manager   *sessionmanager.Manager
	authority *auth.Repo
	server    *httptest.Server
}

func newUIFixture(t *testing.T) *uiFixture {
	t.Helper()
	base := newFixture(t)
	for _, q := range []string{`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('editor','agents','edit'),('viewer','agents','edit'),('outsider','agents','edit')`, `INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('s','ws','agent','shell','UI fixture','idle','/outside','editor','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`} {
		if _, e := base.store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	manager := sessionmanager.New(sessionsrepo.New(base.store), bus, nil, sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir(), Isolated: true})
	bridge, e := uibridge.New(uibridge.Options{BootID: "ui-http-fixture", BootRestore: func() *uibridge.BootRestore { return &uibridge.BootRestore{KeptRunning: 1} }})
	if e != nil {
		t.Fatal(e)
	}
	authority := auth.New(base.store)
	handler, e := NewUI(UIOptions{Store: base.store, Bridge: bridge, Sessions: manager, Resolve: func(r *http.Request) (auth.Context, error) {
		return authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(r *http.Request, _ auth.Context, _ string) error { return r.Context().Err() }})
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &uiFixture{base, bridge, manager, authority, server}
}
func (f *uiFixture) request(t *testing.T, token, method, path, body, conn string) (int, []byte) {
	t.Helper()
	r, e := http.NewRequest(method, f.server.URL+"/api/v1"+path, strings.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	if conn != "" {
		r.Header.Set("X-Otto-Ui-Conn", conn)
	}
	resp, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	raw, e := io.ReadAll(resp.Body)
	if e != nil {
		t.Fatal(e)
	}
	return resp.StatusCode, raw
}
func (f *uiFixture) command(t *testing.T) (string, string, <-chan error) {
	t.Helper()
	c, e := f.bridge.Register(context.Background(), "editor")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(c.Unregister)
	c.OnClientFrame(`{"type":"hello","client_id":"dev","window_id":"w","pane":"main","capabilities":["db_run_query"]}`)
	var ack map[string]any
	select {
	case raw := <-c.Frames():
		if e := json.Unmarshal([]byte(raw), &ack); e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing hello")
	}
	conn := ack["conn_id"].(string)
	done := make(chan error, 1)
	s, e := f.manager.Get(context.Background(), "s")
	if e != nil {
		t.Fatal(e)
	}
	go func() {
		_, e := f.bridge.Dispatch(context.Background(), conn, s, "db_run_query", nil, 2*time.Second)
		done <- e
	}()
	var command map[string]any
	select {
	case raw := <-c.Frames():
		if e := json.Unmarshal([]byte(raw), &command); e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing command")
	}
	return command["id"].(string), conn, done
}
func TestActualUIHTTPHumanReplyAndConnectionAuthority(t *testing.T) {
	t.Parallel()
	f := newUIFixture(t)
	id, conn, done := f.command(t)
	person := f.base.tokens["editor"]
	for _, tt := range []struct {
		token, header, path, body string
		want                      int
	}{{f.base.tokens["viewer"], conn, "result", `{"ok":true}`, 403}, {person, "other", "result", `{"ok":true}`, 403}, {person, "", "result", `{"ok":true}`, 403}, {person, "other", "progress", `{"note":"x","awaiting_human":true}`, 403}, {person, conn, "progress", `{"note":"working","awaiting_human":true}`, 204}, {person, conn, "result", `{"ok":true,"result":{"z":1,"a":2}}`, 204}, {person, conn, "result", `{"ok":true}`, 404}} {
		status, raw := f.request(t, tt.token, "POST", "/ui/commands/"+id+"/"+tt.path, tt.body, tt.header)
		if status != tt.want {
			t.Fatalf("%s got%d %s want%d", tt.path, status, raw, tt.want)
		}
	}
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reply not delivered")
	}
	managed, _, e := f.authority.IssueSessionAPIToken(context.Background(), "editor", "s")
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := f.authority.IssueMCPToken(context.Background(), "editor", nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, token := range []string{managed, mcp} {
		for _, path := range []string{"result", "progress"} {
			body := `{"ok":true}`
			if path == "progress" {
				body = `{}`
			}
			status, raw := f.request(t, token, "POST", "/ui/commands/unknown/"+path, body, conn)
			if status != 403 || !strings.Contains(string(raw), "person's own Otto sign-in") {
				t.Fatalf("agent self-reply %d %s", status, raw)
			}
		}
	}
}
func TestActualUIHTTPGrantOwnerAdminImpersonationAndAudit(t *testing.T) {
	t.Parallel()
	f := newUIFixture(t)
	ctx := context.Background()
	owner := f.base.tokens["editor"]
	for _, tt := range []struct {
		token, body string
		want        int
	}{{f.base.tokens["root"], `{"enabled":true}`, 403}, {f.base.tokens["viewer"], `{"enabled":true}`, 403}, {owner, `{"enabled":true,"future":null}`, 422}, {owner, `{"enabled":true}`, 200}, {f.base.tokens["viewer"], `{"enabled":false}`, 403}, {f.base.tokens["root"], `{"enabled":false}`, 200}} {
		status, raw := f.request(t, tt.token, "POST", "/sessions/s/ui-control", tt.body, "")
		if status != tt.want {
			t.Fatalf("grant got%d %s want%d", status, raw, tt.want)
		}
	}
	impersonated, e := f.authority.IssueImpersonationToken(ctx, "root", "editor", time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	if status, raw := f.request(t, impersonated, "POST", "/sessions/s/ui-control", `{"enabled":true}`, ""); status != 403 || !strings.Contains(string(raw), "impersonated") {
		t.Fatalf("impersonated grant%d %s", status, raw)
	}
	managed, _, e := f.authority.IssueSessionAPIToken(ctx, "editor", "s")
	if e != nil {
		t.Fatal(e)
	}
	if status, raw := f.request(t, managed, "POST", "/sessions/s/ui-control", `{"enabled":true}`, ""); status != 403 || !strings.Contains(string(raw), "person's own") {
		t.Fatalf("agent self-grant%d %s", status, raw)
	}
	row, e := f.manager.Get(ctx, "s")
	if e != nil {
		t.Fatal(e)
	}
	var metadata map[string]any
	if e := json.Unmarshal(row.Meta, &metadata); e != nil {
		t.Fatal(e)
	}
	grant := metadata["ui_control"].(map[string]any)
	if grant["enabled"] != false || grant["granted_by"] != "root" {
		t.Fatal("durable source grant record lost")
	}
	var count int
	if e := f.base.store.Reader.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action IN ('ui_control.grant','ui_control.revoke')`).Scan(&count); e != nil {
		t.Fatal(e)
	}
	if count != 2 {
		t.Fatal("audit count", count)
	}
	id, conn, done := f.command(t)
	_ = id
	_ = conn
	if status, raw := f.request(t, owner, "POST", "/sessions/s/ui-control", `{"enabled":false}`, ""); status != 200 {
		t.Fatalf("deny before grant%d %s", status, raw)
	}
	select {
	case e := <-done:
		if ui, ok := e.(uibridge.UIError); !ok || ui.Code != "cancelled_by_user" {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revoked pending not ended")
	}
}
func TestActualUIHTTPExtractionCatalogAndFeatureBoundary(t *testing.T) {
	t.Parallel()
	f := newUIFixture(t)
	person := f.base.tokens["editor"]
	if _, e := f.base.store.Writer.Exec(`DELETE FROM user_feature_grants WHERE user_id='viewer' AND feature='mcp'`); e != nil {
		t.Fatal(e)
	}
	status, raw := f.request(t, f.base.tokens["viewer"], "GET", "/ui/commands/catalog", "", "")
	if status != 200 || !strings.Contains(string(raw), `"db_run_query"`) {
		t.Fatalf("catalog incorrectly MCP-gated %d", status)
	}
	for _, tt := range []struct {
		method, path, body string
		want               int
	}{{"HEAD", "/ui/commands/catalog", "", 200}, {"POST", "/ui/commands/catalog", `{}`, 405}, {"POST", "/ui/commands/unknown/result", `{}`, 422}, {"POST", "/ui/commands/unknown/result", `{"ok":true,"ok":false}`, 422}, {"POST", "/ui/commands/unknown/progress", `{"note":null}`, 422}, {"POST", "/sessions/s/ui-control", `{"future":}`, 422}, {"POST", "/sessions/s/ui-control", `{"enabled":1}`, 422}, {"POST", "/ui/commands/unknown/result", `{"ok":true,"result":"` + strings.Repeat("x", 1024*1024) + `"}`, 413}, {"GET", "/ui/commands/nope", "", 404}} {
		status, raw := f.request(t, person, tt.method, tt.path, tt.body, "")
		if status != tt.want {
			t.Fatalf("%s got%d %s want%d", tt.path, status, raw, tt.want)
		}
		if tt.method == "HEAD" && len(raw) != 0 {
			t.Fatal("HEAD has body")
		}
	}
	if _, e := f.base.store.Writer.Exec(`DELETE FROM user_feature_grants WHERE user_id='outsider' AND feature='agents'`); e != nil {
		t.Fatal(e)
	}
	if status, raw := f.request(t, f.base.tokens["outsider"], "POST", "/sessions/s/ui-control", `{"enabled":false}`, ""); status != 403 || !strings.Contains(string(raw), "requires agents:edit") {
		t.Fatalf("grant not AgentsEdit gated %d %s", status, raw)
	}
}

func TestActualUIHTTPPositionalErrorPreservesSourceFields(t *testing.T) {
	t.Parallel()
	f := newUIFixture(t)
	id, conn, done := f.command(t)
	status, raw := f.request(t, f.base.tokens["editor"], "POST", "/ui/commands/"+id+"/result", `{"ok":false,"error":["forbidden","synthetic UI error"]}`, conn)
	if status != 204 {
		t.Fatalf("source positional error rejected%d %s", status, raw)
	}
	select {
	case e := <-done:
		ui, ok := e.(uibridge.UIError)
		if !ok || ui.Code != "forbidden" || ui.Message != "synthetic UI error" {
			t.Fatalf("source positional fields lost: %v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reply not delivered")
	}
}

func TestActualUIHTTPWorkspaceAdminAndBestEffortAudit(t *testing.T) {
	t.Parallel()
	f := newUIFixture(t)
	if _, e := f.base.store.Writer.Exec(`UPDATE workspace_members SET role='admin' WHERE workspace_id='ws' AND user_id='viewer'`); e != nil {
		t.Fatal(e)
	}
	if status, raw := f.request(t, f.base.tokens["viewer"], "POST", "/sessions/s/ui-control", `{"enabled":false}`, ""); status != 200 {
		t.Fatalf("legitimate workspace admin stop rejected%d %s", status, raw)
	}
	if _, e := f.base.store.Writer.Exec(`CREATE TRIGGER synthetic_audit_failure BEFORE INSERT ON audit_log BEGIN SELECT RAISE(FAIL,'synthetic audit failure'); END`); e != nil {
		t.Fatal(e)
	}
	if status, raw := f.request(t, f.base.tokens["editor"], "POST", "/sessions/s/ui-control", `{"enabled":true}`, ""); status != 200 {
		t.Fatalf("source best-effort audit hardened into grant failure%d %s", status, raw)
	}
	row, e := f.manager.Get(context.Background(), "s")
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(row.Meta), `"enabled":true`) {
		t.Fatal("successful grant lost on audit failure")
	}
}
func TestActualUIHTTPSourceBodyLimitSeparation(t *testing.T) {
	t.Parallel()
	f := newUIFixture(t)
	token := f.base.tokens["editor"]
	exact := `{"ok":true}` + strings.Repeat(" ", MaxUIResultBytes-len(`{"ok":true}`))
	if status, raw := f.request(t, token, "POST", "/ui/commands/unknown/result", exact, ""); status != 404 {
		t.Fatalf("source exact1MiB rejected%d %s", status, raw)
	}
	if status, raw := f.request(t, token, "POST", "/ui/commands/unknown/result", exact+" ", ""); status != 413 {
		t.Fatalf("source result1MiB+1 accepted%d %s", status, raw)
	}
	progress := `{"note":"` + strings.Repeat("x", MaxUIResultBytes) + `"}`
	if status, raw := f.request(t, token, "POST", "/ui/commands/unknown/progress", progress, ""); status != 404 {
		t.Fatalf("result-only cap incorrectly restricted progress%d %s", status, raw)
	}
}

func TestActualUIHTTPBorrowsConfiguredSourceGrantCache(t *testing.T) {
	t.Parallel()
	f := newUIFixture(t)
	ctx := context.Background()
	credential, e := f.authority.Authenticate(ctx, f.base.tokens["editor"])
	if e != nil {
		t.Fatal(e)
	}
	grants := access.NewGrantsRepo(f.base.store).WithCache(access.NewGrantCache())
	if e := grants.CheckGlobal(ctx, credential.EffectiveUser, access.Agents, access.Edit, "denied"); e != nil {
		t.Fatal(e)
	}
	if _, e := f.base.store.Writer.Exec(`DELETE FROM user_feature_grants WHERE user_id='editor' AND feature='agents'`); e != nil {
		t.Fatal(e)
	}
	handler, e := NewUI(UIOptions{Store: f.base.store, Bridge: f.bridge, Sessions: f.manager, Grants: grants, Resolve: func(r *http.Request) (auth.Context, error) {
		return f.authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(r *http.Request, _ auth.Context, _ string) error { return r.Context().Err() }})
	if e != nil {
		t.Fatal(e)
	}
	f.server = httptest.NewServer(handler)
	t.Cleanup(f.server.Close)
	if status, raw := f.request(t, f.base.tokens["editor"], "POST", "/sessions/s/ui-control", `{"enabled":true}`, ""); status != 200 {
		t.Fatalf("actual host cache replaced with fresh authority%d %s", status, raw)
	}
}

type uiLogSink struct {
	mu sync.Mutex
	bytes.Buffer
}

func (s *uiLogSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Buffer.Write(p)
}
func (s *uiLogSink) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.Buffer.String() }
func TestActualUIHTTPFailedAuditRecordsSourceWarning(t *testing.T) {
	t.Parallel()
	f := newUIFixture(t)
	sink := &uiLogSink{}
	logger := slog.New(slog.NewJSONHandler(sink, nil))
	handler, e := NewUI(UIOptions{Store: f.base.store, Bridge: f.bridge, Sessions: f.manager, Logger: logger, Resolve: func(r *http.Request) (auth.Context, error) {
		return f.authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(r *http.Request, _ auth.Context, _ string) error { return r.Context().Err() }})
	if e != nil {
		t.Fatal(e)
	}
	f.server = httptest.NewServer(handler)
	t.Cleanup(f.server.Close)
	if _, e := f.base.store.Writer.Exec(`CREATE TRIGGER synthetic_audit_failure BEFORE INSERT ON audit_log BEGIN SELECT RAISE(FAIL,'synthetic audit failure'); END`); e != nil {
		t.Fatal(e)
	}
	if status, raw := f.request(t, f.base.tokens["editor"], "POST", "/sessions/s/ui-control", `{"enabled":true}`, ""); status != 200 {
		t.Fatalf("source public grant semantics changed%d %s", status, raw)
	}
	if log := sink.String(); !strings.Contains(log, "audit insert failed (best-effort)") || !strings.Contains(log, "ui_control.grant") || !strings.Contains(log, "synthetic audit failure") {
		t.Fatal("underlying audit failure silently hidden")
	}
}
