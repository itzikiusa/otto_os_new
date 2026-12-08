package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

// Source mcp-http-tokens.spec.ts drives this same settings write before token B.
// The HTTP test fails at the missing mount rather than guessing at policy drift.
func TestMCPRootActualSettingsTrustGrantHTTP(t *testing.T) { mcpRootActualTrustGrant(t, true) }

// This control establishes that the existing governed token path already has
// the source approval behavior when the exact same state row is actually set.
func TestMCPRootActualSettingsTrustGrantRepositoryControl(t *testing.T) {
	mcpRootActualTrustGrant(t, false)
}

func mcpRootActualTrustGrant(t *testing.T, throughHTTP bool) {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.apiOrigin = "http://" + server.Listener.Addr().String()
		o.Secrets = secrets.NewFileStore(t.TempDir())
		home := t.TempDir()
		o.Home = func() (string, bool) { return home, true }
	})
	server.Config.Handler = f.app.handler
	server.Start()
	t.Cleanup(server.Close)
	user, token := seedAccount(t, f, "mcp-trust-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "MCP trust", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/workflows", `{"name":"HTTP Flow"}`, token, nil)
	if w.Code != 200 && w.Code != 201 {
		t.Fatalf("actual workflow creation: %d %s", w.Code, w.Body.String())
	}
	workflow := jsonBody(t, w)["id"].(string)
	w = call(t, f.app.handler, "PATCH", "/api/v1/mcp/otto-server", `{"enabled":true,"tools":["otto.list_workflows","otto.run_workflow","otto.list_repos"]}`, token, nil)
	if w.Code != 200 {
		t.Fatalf("actual catalog: %d %s", w.Code, w.Body.String())
	}
	apply := func(value string) {
		t.Helper()
		if throughHTTP {
			w := call(t, f.app.handler, "PUT", "/api/v1/settings", `{"mcp_trust_token_write_grant":`+value+`}`, token, nil)
			if w.Code != 200 {
				t.Fatalf("source PUT settings required before token grant decision: %d %s", w.Code, w.Body.String())
			}
			if got := jsonBody(t, w)["mcp_trust_token_write_grant"]; got != (value == "true") {
				t.Fatal("PUT did not return source setting", got)
			}
			w = call(t, f.app.handler, "GET", "/api/v1/settings", "", token, nil)
			if w.Code != 200 || jsonBody(t, w)["mcp_trust_token_write_grant"] != (value == "true") {
				t.Fatalf("source GET settings lost trust preference: %d %s", w.Code, w.Body.String())
			}
		} else if e := settings.New(f.store).Put(context.Background(), "mcp_trust_token_write_grant", []byte(value)); e != nil {
			t.Fatal(e)
		}
	}
	apply("false")
	readTools := []string{"list_workflows"}
	a, _, e := auth.New(f.store).IssueMCPTokenWithScope(context.Background(), user.ID, nil, auth.MCPScope{Tools: &readTools, AllowWrites: false})
	if e != nil {
		t.Fatal(e)
	}
	b, _, e := auth.New(f.store).IssueMCPTokenWithScope(context.Background(), user.ID, nil, auth.UnrestrictedMCPScope())
	if e != nil {
		t.Fatal(e)
	}
	rpc := func(bearer, method string, params any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		w := call(t, f.app.handler, "POST", "/api/v1/mcp/http", string(body), bearer, nil)
		if w.Code != 200 {
			t.Fatalf("%s HTTP status: %d %s", method, w.Code, w.Body.String())
		}
		return jsonBody(t, w)
	}
	invoke := func(bearer, name string, args any) map[string]any {
		t.Helper()
		r := rpc(bearer, "tools/call", map[string]any{"name": name, "arguments": args})
		result, ok := r["result"].(map[string]any)
		if !ok {
			t.Fatal(r)
		}
		var text strings.Builder
		for _, entry := range result["content"].([]any) {
			text.WriteString(entry.(map[string]any)["text"].(string))
		}
		var out map[string]any
		if e := json.Unmarshal([]byte(text.String()), &out); e != nil {
			t.Fatal(e, text.String())
		}
		return out
	}
	names := func(bearer string) map[string]bool {
		t.Helper()
		r := rpc(bearer, "tools/list", nil)
		out := map[string]bool{}
		for _, entry := range r["result"].(map[string]any)["tools"].([]any) {
			out[entry.(map[string]any)["name"].(string)] = true
		}
		return out
	}
	list := names(a)
	if !list["otto.list_workflows"] || list["otto.run_workflow"] || list["otto.list_repos"] {
		t.Fatal("read token catalog scope", list)
	}
	read := invoke(a, "otto.list_workflows", map[string]any{"workspace_id": ws.ID})
	raw, _ := json.Marshal(read)
	if read["executed"] != true || !strings.Contains(string(raw), workflow) {
		t.Fatal("actual read did not return workflow", read)
	}
	for _, tool := range []string{"otto.run_workflow", "otto.list_repos"} {
		denied := invoke(a, tool, map[string]any{"workspace_id": ws.ID, "workflow_id": workflow})
		raw, _ := json.Marshal(denied)
		if denied["executed"] != false || !strings.Contains(string(raw), "token scope") {
			t.Fatal("read token scope denial", denied)
		}
	}
	list = names(b)
	if !list["otto.list_workflows"] || !list["otto.run_workflow"] {
		t.Fatal("write token catalog", list)
	}
	pending := invoke(b, "otto.run_workflow", map[string]any{"workflow_id": workflow})
	if pending["decision"] != "pending_approval" || pending["executed"] != false || pending["approval_id"] == "" || pending["approval_id"] == nil {
		t.Fatal("writes-allowed token must reach source approval when trust=false", pending)
	}
	var approvalTool, approvalStatus, approvalUser, approvalWorkspace string
	if e := f.store.Reader.QueryRow("SELECT tool,status,requested_by,workspace_id FROM mcp_approvals WHERE id=?", pending["approval_id"]).Scan(&approvalTool, &approvalStatus, &approvalUser, &approvalWorkspace); e != nil || approvalTool != "otto.run_workflow" || approvalStatus != "pending" || approvalUser != user.ID || approvalWorkspace != ws.ID {
		t.Fatal("actual approval lost caller/workspace binding", approvalTool, approvalStatus, approvalUser, approvalWorkspace, e)
	}
	var runs int
	if e := f.store.Reader.QueryRow("SELECT count(*) FROM workflow_runs WHERE workflow_id=?", workflow).Scan(&runs); e != nil || runs != 0 {
		t.Fatal("pending call executed workflow", runs, e)
	}
	// Both settings reads and updates share the actual Runtime's cache/state.
	// The source default/opt-in write grant skips only approval; execution still
	// rejects this deliberately empty graph before any provider can be spawned.
	apply("true")
	allowed := invoke(b, "otto.run_workflow", map[string]any{"workflow_id": workflow})
	allowedRaw, _ := json.Marshal(allowed)
	if allowed["executed"] != true || allowed["decision"] != "error" || !strings.Contains(string(allowedRaw), "Add at least one step before running.") {
		t.Fatal("restored explicit write grant failed to enter real executor", allowed)
	}
	w = call(t, f.app.handler, "POST", "/api/v1/mcp/http", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "invalid-private-token", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status %d", w.Code)
	}
}
