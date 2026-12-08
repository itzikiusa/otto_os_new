package mcphttp

import (
	"context"
	"encoding/json"
	"fmt"
	sqlite "github.com/mattn/go-sqlite3"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type gatewayPeer struct {
	starts, calls atomic.Int32
	hook          atomic.Pointer[func() error]
	observed      chan json.RawMessage
	started       chan struct{}
	block         atomic.Bool
}

func gatewayFixtureServer(t *testing.T, f *outwardFixture, name string) (mcp.ServerDetail, *gatewayPeer) {
	t.Helper()
	p := &gatewayPeer{observed: make(chan json.RawMessage, 32), started: make(chan struct{}, 1)}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		var result any = map[string]any{}
		switch request.Method {
		case "initialize":
			p.starts.Add(1)
			if hook := p.hook.Load(); hook != nil {
				if err := (*hook)(); err != nil {
					t.Error(err)
				}
			}
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "isolated-fixture", "version": "1"}}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/call":
			p.calls.Add(1)
			p.observed <- append(json.RawMessage(nil), request.Params...)
			if p.block.Load() {
				select {
				case p.started <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				return
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "actual isolated MCP protocol result"}}, "password": "synthetic-peer-secret", "isError": false}
		default:
			t.Errorf("gateway must not discover or simulate extra peer operations: %s", request.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(request.ID), "result": result}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(peer.Close)
	registry := mcprepo.NewRegistry(f.store)
	server, err := registry.Create(context.Background(), mcp.NewServerRow{WorkspaceID: "ws", Name: name, Transport: "http", URL: &peer.URL, Enabled: true, InjectionRisk: "medium", DefaultToolAccess: "allow", CreatedBy: "root"})
	if err != nil {
		t.Fatal(err)
	}
	tools := mcprepo.NewTools(f.store)
	if err = tools.UpsertDiscovered(context.Background(), server.ID, []mcp.DiscoveredTool{{Name: "read__items", RiskLabel: "read", InjectionRisk: "low", InputSchema: map[string]any{"type": "object"}, Annotations: map[string]any{}}, {Name: "delete_items", Mutating: true, RiskLabel: "dangerous", InjectionRisk: "high", InputSchema: map[string]any{}, Annotations: map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	return server, p
}
func setGatewayPolicy(t *testing.T, f *outwardFixture, id string, mode access.AccessMode, viewerOps []string) {
	t.Helper()
	repo := access.NewResourceAccessRepo(f.store)
	policy, err := repo.GetLivePolicy(context.Background(), access.MCPServer, id)
	if err != nil {
		t.Fatal(err)
	}
	policy.Mode = mode
	policy.Rules = nil
	if mode == access.Enforced && viewerOps != nil {
		policy.Rules = []access.AccessRule{{ID: "viewer", SubjectKind: access.SubjectUser, SubjectID: "viewer", Effect: access.Allow, Operations: viewerOps, GrantableOperations: []string{}}}
	}
	if _, err = repo.PutPolicy(context.Background(), policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}
}
func gatewayBody(id, tool, extra string) string {
	return `{"server_id":"` + id + `","tool":"` + tool + `","workspace_id":"ws"` + extra + `}`
}
func TestGatewayActualListingVisibilityAndNativeViewTier(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	server, peer := gatewayFixtureServer(t, f, "Raw Name__fixture")
	setGatewayPolicy(t, f, server.ID, access.Enforced, []string{"discover", "invoke"})
	tools := mcprepo.NewTools(f.store)
	disabled, err := tools.GetByName(ctx, server.ID, "delete_items")
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err = tools.Patch(ctx, disabled.ID, mcprepo.ToolPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	// An enabled un-managed legacy entry is skipped, but an enforced one is not.
	legacy, lp := gatewayFixtureServer(t, f, "Legacy only")
	setGatewayPolicy(t, f, legacy.ID, access.Legacy, nil)
	if _, err = f.store.Writer.Exec(`UPDATE mcp_servers SET managed=0 WHERE id=?`, legacy.ID); err != nil {
		t.Fatal(err)
	}
	inactive, ip := gatewayFixtureServer(t, f, "Disabled")
	if _, err = mcprepo.NewRegistry(f.store).Update(ctx, inactive.ID, mcprepo.ServerPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	w := f.send(t, f.tokens["viewer"], "GET", "/api/v1/mcp/gateway/tools?workspace_id=ws", "", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	listed := responseObject(t, w)["tools"].([]any)
	if len(listed) != 1 {
		t.Fatal(w.Body.String())
	}
	row := listed[0].(map[string]any)
	if row["name"] != "mcp__Raw Name__fixture__read__items" || row["server_id"] != server.ID || row["tool"] != "read__items" || row["risk_label"] != "read" {
		t.Fatal(row)
	}
	if peer.starts.Load() != 0 || lp.starts.Load() != 0 || ip.starts.Load() != 0 {
		t.Fatal("listing eagerly contacted owner-configured peers")
	}
	// Source gateway POST uses MCP View for enforced resources. Native resource
	// invoke and workspace Viewer remain independently required.
	w = f.send(t, f.tokens["viewer"], "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", `,"arguments":{"z_first":1,"a_last":2},"session_id":"spoofed-session"`), "application/json")
	if w.Code != 200 {
		t.Fatal("source enforced viewer rejected", w.Code, w.Body.String())
	}
	result := responseObject(t, w)
	if result["executed"] != true || result["decision"] != "allowed" || strings.Contains(w.Body.String(), "synthetic-peer-secret") {
		t.Fatal(w.Body.String())
	}
	params := <-peer.observed
	if !strings.Contains(string(params), `"arguments":{"z_first":1,"a_last":2}`) {
		t.Fatal("source ordered arguments changed", string(params))
	}
	w = f.send(t, f.tokens["viewer"], "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", ``), "application/json")
	if w.Code != 200 || responseObject(t, w)["executed"] != true {
		t.Fatal(w.Code, w.Body.String())
	}
	<-peer.observed
	if peer.starts.Load() != 1 || peer.calls.Load() != 2 || f.handler.options.Service.PooledClients() != 1 {
		t.Fatal("gateway did not reuse actual shared service pool", peer.starts.Load(), peer.calls.Load())
	}
	var kind, direction string
	var session *string
	if err = f.store.Reader.QueryRow(`SELECT caller_kind,direction,caller_session_id FROM mcp_call_log WHERE server_id=? ORDER BY rowid LIMIT 1`, server.ID).Scan(&kind, &direction, &session); err != nil || kind != "gateway" || direction != "outbound" || session != nil {
		t.Fatal("source gateway actor/session binding changed", kind, direction, session, err)
	}
	// Revoking native invoke applies to next gateway call, without any new grant.
	setGatewayPolicy(t, f, server.ID, access.Enforced, []string{"discover"})
	w = f.send(t, f.tokens["viewer"], "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", ``), "application/json")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "MCP tool access denied") || peer.calls.Load() != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	// Source does allow an unmanaged entry when its native policy is enforced.
	setGatewayPolicy(t, f, legacy.ID, access.Enforced, []string{"discover", "invoke"})
	w = f.send(t, f.tokens["viewer"], "GET", "/api/v1/mcp/gateway/tools?workspace_id=ws", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "mcp__Legacy only__read__items") || lp.starts.Load() != 0 {
		t.Fatal("enforced unmanaged listing was tightened or eager", w.Code, w.Body.String())
	}
	w = f.send(t, f.tokens["viewer"], "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(legacy.ID, "read__items", ``), "application/json")
	if w.Code != 200 || responseObject(t, w)["executed"] != true || lp.calls.Load() != 1 {
		t.Fatal("source enforced unmanaged invocation rejected", w.Code, w.Body.String())
	}
	<-lp.observed

}
func TestGatewayLegacyEditWorkspaceAndDTOAuthority(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	server, peer := gatewayFixtureServer(t, f, "legacy-managed")
	setGatewayPolicy(t, f, server.ID, access.Legacy, nil)
	w := f.send(t, f.tokens["viewer"], "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", ``), "application/json")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := f.store.Writer.Exec(`UPDATE workspace_members SET role='editor' WHERE user_id='viewer' AND workspace_id='ws'`); err != nil {
		t.Fatal(err)
	}
	w = f.send(t, f.tokens["viewer"], "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", ``), "application/json")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "legacy MCP invocation requires edit") {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := f.store.Writer.Exec(`UPDATE user_feature_grants SET capability='edit' WHERE user_id='viewer' AND feature='mcp'`); err != nil {
		t.Fatal(err)
	}
	w = f.send(t, f.tokens["viewer"], "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", ``), "application/json")
	if w.Code != 200 || responseObject(t, w)["executed"] != true {
		t.Fatal(w.Code, w.Body.String())
	}
	<-peer.observed
	for _, tt := range []struct {
		who, method, path, body string
		status                  int
		message                 string
	}{
		{"root", "POST", "/api/v1/mcp/gateway/invoke", strings.Replace(gatewayBody(server.ID, "read__items", ``), `"workspace_id":"ws"`, `"workspace_id":"other"`, 1), 403, "MCP workspace mismatch"},
		{"outsider", "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", ``), 403, ""},
		{"root", "POST", "/api/v1/mcp/gateway/invoke", `{"server_id":"` + server.ID + `","tool":"read__items"}`, 422, "workspace_id"},
		{"root", "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", `,"session_id":3`), 422, "session_id"},
		{"root", "GET", "/api/v1/mcp/gateway/tools", "", 400, "workspace_id"},
		{"root", "GET", "/api/v1/mcp/gateway/tools?workspace_id=ws&workspace_id=other", "", 400, "duplicate field"},
	} {
		w = f.send(t, f.tokens[tt.who], tt.method, tt.path, tt.body, "application/json")
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.message) {
			t.Fatal(tt.method, tt.path, w.Code, w.Body.String())
		}
	}
	if peer.calls.Load() != 1 {
		t.Fatal("invalid request reached peer", peer.calls.Load())
	}
}
func TestGatewayPendingNoticeApprovalReplayAndCriticalAudit(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	server, peer := gatewayFixtureServer(t, f, "approvals")
	setGatewayPolicy(t, f, server.ID, access.Legacy, nil)
	sub := f.bus.Subscribe()
	defer sub.Close()
	body := gatewayBody(server.ID, "delete_items", `,"arguments":{"fixture":"same"},"session_id":"spoof"`)
	w := f.send(t, f.tokens["editor"], "POST", "/api/v1/mcp/gateway/invoke", body, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	o := responseObject(t, w)
	if o["decision"] != "pending_approval" || o["executed"] != false || peer.calls.Load() != 0 {
		t.Fatal(w.Body.String())
	}
	eventCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	ev, err := sub.Recv(eventCtx)
	if err != nil {
		t.Fatal(err)
	}
	notice, ok := ev.(events.Notice)
	if !ok || notice.Level != "warn" || notice.Title != "MCP approval needed" || notice.Body != "A governed MCP tool 'delete_items' is awaiting approval." {
		t.Fatal(ev)
	}
	id := o["approval_id"].(string)
	card, err := mcprepo.NewApprovals(f.store).Get(ctx, id)
	if err != nil || card.RequestedByKind == nil || *card.RequestedByKind != "gateway" || card.RequestedBySessionID != nil {
		t.Fatal(card, err)
	}
	approved := f.fixture.request(t, "root", "POST", "/api/v1/mcp/approvals/"+id+"/decide", `{"approved":true}`)
	if approved.Code != 200 {
		t.Fatal(approved.Code, approved.Body.String())
	}
	w = f.send(t, f.tokens["editor"], "POST", "/api/v1/mcp/gateway/invoke", body, "application/json")
	if w.Code != 200 || responseObject(t, w)["executed"] != true || peer.calls.Load() != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	<-peer.observed
	w = f.send(t, f.tokens["editor"], "POST", "/api/v1/mcp/gateway/invoke", body, "application/json")
	if w.Code != 200 || responseObject(t, w)["decision"] != "pending_approval" || peer.calls.Load() != 1 {
		t.Fatal("approval became replayable", w.Code, w.Body.String())
	}
	if _, err = f.store.Writer.Exec(`CREATE TRIGGER fail_gateway_log BEFORE INSERT ON mcp_call_log BEGIN SELECT RAISE(ABORT,'synthetic critical audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	w = f.send(t, f.tokens["editor"], "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", ``), "application/json")
	if w.Code != 500 || peer.calls.Load() != 1 {
		t.Fatal("critical audit failure allowed downstream effect", w.Code, w.Body.String())
	}
}
func TestGatewayFinalAuthorizationAfterActualHandshake(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	server, peer := gatewayFixtureServer(t, f, "final-authority")
	setGatewayPolicy(t, f, server.ID, access.Enforced, []string{"discover", "invoke"})
	hook := func() error {
		repo := access.NewResourceAccessRepo(f.store)
		p, err := repo.GetLivePolicy(context.Background(), access.MCPServer, server.ID)
		if err != nil {
			return err
		}
		p.Rules[0].Operations = []string{"discover"}
		_, err = repo.PutPolicy(context.Background(), p, p.Revision, access.AccessActor{RealUserID: "root"})
		return err
	}
	peer.hook.Store(&hook)
	w := f.send(t, f.tokens["viewer"], "POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", ``), "application/json")
	if w.Code != 200 || responseObject(t, w)["decision"] != "denied" || responseObject(t, w)["executed"] != false || peer.starts.Load() != 1 || peer.calls.Load() != 0 {
		t.Fatal("revoked native authority reached effect", w.Code, w.Body.String(), peer.starts.Load(), peer.calls.Load())
	}
}

func TestGatewayListingCallerFactsDoNotScaleWithTools(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	server, peer := gatewayFixtureServer(t, f, "query-budget")
	setGatewayPolicy(t, f, server.ID, access.Enforced, []string{"discover", "invoke"})
	// Count real SQLite prepare-time reads on one isolated reader connection.
	// No global driver/profile state or SQL/query argument logging is involved.
	f.store.Reader.SetMaxOpenConns(1)
	conn, err := f.store.Reader.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var facts atomic.Int64
	if err = conn.Raw(func(raw any) error {
		raw.(*sqlite.SQLiteConn).RegisterAuthorizer(func(op int, table, column, database string) int {
			if op == sqlite.SQLITE_READ && (table == "user_feature_grants" || table == "workspace_members" || table == "access_group_members") {
				facts.Add(1)
			}
			return sqlite.SQLITE_OK
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	t.Cleanup(func() {
		c, e := f.store.Reader.Conn(context.Background())
		if e == nil {
			defer c.Close()
			_ = c.Raw(func(raw any) error { raw.(*sqlite.SQLiteConn).RegisterAuthorizer(nil); return nil })
		}
	})
	list := func() int64 {
		t.Helper()
		facts.Store(0)
		w := f.send(t, f.tokens["viewer"], "GET", "/api/v1/mcp/gateway/tools?workspace_id=ws", "", "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return facts.Load()
	}
	baseline := list()
	if baseline == 0 {
		t.Fatal("caller fact instrumentation did not observe actual reads")
	}
	tools := []mcp.DiscoveredTool{}
	for i := 0; i < 40; i++ {
		tools = append(tools, mcp.DiscoveredTool{Name: fmt.Sprintf("read_%02d", i), RiskLabel: "read", InjectionRisk: "low", InputSchema: map[string]any{}, Annotations: map[string]any{}})
	}
	if err := mcprepo.NewTools(f.store).UpsertDiscovered(ctx, server.ID, tools); err != nil {
		t.Fatal(err)
	}
	if got := list(); got != baseline {
		t.Fatalf("caller facts grew with40tools: baseline%d got%d", baseline, got)
	}
	if peer.starts.Load() != 0 {
		t.Fatal("listing started a peer")
	}
}
func TestGatewayRestrictedCredentialsAndCancellationJoinActualPeer(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	server, peer := gatewayFixtureServer(t, f, "cancellation")
	setGatewayPolicy(t, f, server.ID, access.Legacy, nil)
	token, err := f.authority.IssueMCPToken(ctx, "root", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ method, path, body string }{{"GET", "/api/v1/mcp/gateway/tools?workspace_id=ws", ""}, {"POST", "/api/v1/mcp/gateway/invoke", gatewayBody(server.ID, "read__items", ``)}} {
		w := f.send(t, token, tt.method, tt.path, tt.body, "application/json")
		if w.Code != 403 {
			t.Fatal("restricted token reached native gateway", w.Code, w.Body.String())
		}
	}
	peer.block.Store(true)
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	request := httptest.NewRequest("POST", "http://fixture/api/v1/mcp/gateway/invoke", strings.NewReader(gatewayBody(server.ID, "read__items", ``))).WithContext(callCtx)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+f.tokens["editor"])
	done := make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(httptest.NewRecorder(), request) }()
	select {
	case <-peer.started:
	case <-time.After(3 * time.Second):
		t.Fatal("actual downstream call did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("gateway failed to join canceled service call")
	}
	var ok bool
	var failure *string
	if err := f.store.Reader.QueryRow(`SELECT ok,error FROM mcp_call_log WHERE server_id=?`, server.ID).Scan(&ok, &failure); err != nil || ok || failure == nil || *failure != "call aborted before completion" {
		t.Fatal("source canceled-call audit did not finalize", ok, failure, err)
	}
	if peer.calls.Load() != 1 {
		t.Fatal("cancellation replayed the effect", peer.calls.Load())
	}
}
