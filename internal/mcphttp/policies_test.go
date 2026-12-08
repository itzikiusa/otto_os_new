package mcphttp

import (
	"encoding/json"
	"otto/internal/mcp"
	"strings"
	"testing"
)

func TestSourcePolicyHTTPAdminDefaultsImportAndLiteralRoutes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// Source MCP Admin permits policy management even without membership in a
	// named workspace; the handler does not invent a workspace fence here.
	response := f.request(t, "outsider", "POST", "/api/v1/mcp/policies", `{"name":"policy","effect":"deny","match":{"tool":"blocked"}}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var row mcp.PolicyRule
	if err := json.Unmarshal(response.Body.Bytes(), &row); err != nil || !row.Enabled || row.Priority != 100 {
		t.Fatal(row, err)
	}
	response = f.request(t, "outsider", "PATCH", "/api/v1/mcp/policies/"+row.ID, `{"match":null,"enabled":false}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	if err := json.Unmarshal(response.Body.Bytes(), &row); err != nil || row.Enabled || row.Match.(map[string]any)["tool"] != "blocked" {
		t.Fatal(row, err)
	}
	response = f.request(t, "outsider", "POST", "/api/v1/mcp/policies/import", `{"replace":true,"policies":[{"name":"invalid","effect":"unknown"}]}`)
	if response.Code != 400 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = f.request(t, "outsider", "GET", "/api/v1/mcp/policies/export", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var exported struct {
		Version  int              `json:"version"`
		Policies []mcp.PolicyRule `json:"policies"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &exported); err != nil || exported.Version != 1 || len(exported.Policies) != 1 {
		t.Fatal(exported, err)
	}
	response = f.request(t, "outsider", "DELETE", "/api/v1/mcp/policies/export", "")
	if response.Code != 405 || strings.Contains(response.Header().Get("Allow"), "DELETE") {
		t.Fatal("literal route fell through to policy-id deletion", response.Code, response.Header())
	}
	response = f.request(t, "outsider", "POST", "/api/v1/mcp/policies/import", `{"replace":true,"policies":[{"name":"new","effect":"allow"}]}`)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"imported":1`) {
		t.Fatal(response.Code, response.Body.String())
	}
	response = f.request(t, "outsider", "GET", "/api/v1/mcp/policies", "")
	var rows []mcp.PolicyRule
	if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Name != "new" {
		t.Fatal(rows, err)
	}
}
