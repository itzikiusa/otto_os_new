package mcphttp

import (
	"context"
	"net/http/httptest"
	"otto/internal/auth"
	"strings"
	"testing"
)

func TestManagedNativeInvocationDoesNotGrantMCPManagement(t *testing.T) {
	f := newOutwardFixture(t)
	if _, err := f.store.Writer.Exec(`DELETE FROM user_feature_grants WHERE user_id='editor' AND feature='mcp'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('managed-native','ws','agent','shell','Fixture','idle','/outside','editor','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	managed, _, err := f.authority.IssueSessionAPIToken(context.Background(), "editor", "managed-native")
	if err != nil {
		t.Fatal(err)
	}
	enabled := f.send(t, managed, "GET", "/api/v1/mcp/otto-server/enabled", "", "")
	if enabled.Code != 200 {
		t.Fatalf("managed capability projection requires MCP management: %d %s", enabled.Code, enabled.Body.String())
	}
	denied := f.send(t, managed, "POST", "/api/v1/mcp/otto-tools/invoke", `{"tool":"otto.comment_pr","arguments":{"repo_id":"synthetic","number":7,"body":"synthetic"}}`, "application/json")
	if denied.Code != 200 || !strings.Contains(denied.Body.String(), `"decision":"denied"`) {
		t.Fatalf("managed call did not reach actual governed enable decision: %d %s", denied.Code, denied.Body.String())
	}
	if f.guardCalls != 2 {
		t.Fatalf("source guard was skipped: calls=%d", f.guardCalls)
	}
	for _, token := range []string{managed, f.tokens["editor"]} {
		for _, route := range []struct{ method, path, body string }{
			{"PATCH", "/api/v1/mcp/otto-server", `{"enabled":true}`},
			{"POST", "/api/v1/mcp/auto-approve", `{"name":"must not create"}`},
			{"POST", "/api/v1/mcp/tokens", `{}`},
			{"POST", "/api/v1/mcp/http", `{"id":1,"method":"tools/list"}`},
			{"GET", "/api/v1/mcp/otto-server", ""},
		} {
			response := f.send(t, token, route.method, route.path, route.body, "application/json")
			if response.Code != 403 {
				t.Errorf("managed capability exception reached MCP management/RPC: %s %s status=%d %s", route.method, route.path, response.Code, response.Body.String())
			}
		}
	}
	share, _, err := f.authority.IssueShareToken(context.Background(), "editor", "managed-native", auth.Editor, 3600, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ method, path, body string }{
		{"GET", "/api/v1/mcp/otto-server/enabled", ""},
		{"POST", "/api/v1/mcp/otto-tools/invoke", `{"tool":"otto.comment_pr"}`},
		{"POST", "/api/v1/mcp/tool-calls", `{"tool":"synthetic","ok":false}`},
	} {
		response := f.send(t, share, route.method, route.path, route.body, "application/json")
		if response.Code != 403 {
			t.Errorf("share token entered managed exception: %s %s %d", route.method, route.path, response.Code)
		}
	}
	// Source behavior ignores caller-supplied attribution and stamps the token's
	// own session. A foreign attribution is denied without dropping its own audit.
	request := httptest.NewRequest("POST", "/api/v1/mcp/tool-calls", strings.NewReader(`{"tool":"foreign-attribution-control","ok":false,"session_id":"foreign-session","workspace_id":"foreign-workspace"}`))
	request.Header.Set("Authorization", "Bearer "+managed)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Otto-Session", "foreign-session")
	response := httptest.NewRecorder()
	f.handler.ServeHTTP(response, request)
	if response.Code != 204 {
		t.Fatalf("source own-audit append failed: %d %s", response.Code, response.Body.String())
	}
	var stampedSession, stampedWorkspace string
	if err := f.store.Reader.QueryRow(`SELECT session_id,workspace_id FROM mcp_tool_calls WHERE tool='foreign-attribution-control'`).Scan(&stampedSession, &stampedWorkspace); err != nil {
		t.Fatal(err)
	}
	if stampedSession != "managed-native" || stampedWorkspace != "ws" {
		t.Fatalf("foreign audit attribution accepted: session=%s workspace=%s", stampedSession, stampedWorkspace)
	}

}
