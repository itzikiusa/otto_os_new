package mcphttp

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"strings"
	"testing"
)

func TestSourceToolPatchHTTPPreservesConfigureGateAndRiskOverride(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	server := createServer(t, f)
	ctx := context.Background()
	tools := mcprepo.NewTools(f.store)
	// Pass the independent feature-write gate to exercise resource hiding.
	if _, err := f.store.Writer.Exec(`UPDATE user_feature_grants SET capability='edit' WHERE user_id='viewer' AND feature='mcp'`); err != nil {
		t.Fatal(err)
	}
	if err := tools.UpsertDiscovered(ctx, server.ID, []mcp.DiscoveredTool{{Name: "read_items", RiskLabel: "read", InjectionRisk: "low", InputSchema: map[string]any{}, Annotations: map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	tool, err := tools.GetByName(ctx, server.ID, "read_items")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/mcp/tools/" + tool.ID
	if response := f.request(t, "viewer", "PATCH", path, `{"enabled":false}`); response.Code != 404 {
		t.Fatal("undiscoverable tool must be hidden", response.Code, response.Body.String())
	}
	response := f.request(t, "root", "PATCH", path, `{"enabled":false,"require_approval":true,"risk_label":"source-arbitrary-label","injection_risk":"source-arbitrary-risk"}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	if err = json.Unmarshal(response.Body.Bytes(), &tool); err != nil || tool.Enabled || !tool.RequireApproval || !tool.RiskOverridden || tool.RiskLabel != "source-arbitrary-label" {
		t.Fatal(tool, err)
	}
	// Source does not add enum validation; risk overrides survive discovery.
	if err = tools.UpsertDiscovered(ctx, server.ID, []mcp.DiscoveredTool{{Name: "read_items", RiskLabel: "dangerous", InjectionRisk: "high", InputSchema: map[string]any{}, Annotations: map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	tool, err = tools.Get(ctx, tool.ID)
	if err != nil || tool.RiskLabel != "source-arbitrary-label" || tool.Enabled {
		t.Fatal(tool, err)
	}
}

func TestSourceAllowlistHTTPValidationAtomicityAndVisibility(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	server := createServer(t, f)
	ctx := context.Background()
	path := "/api/v1/workspaces/ws/mcp/allowlist"
	body := `{"entries":[{"server_id":"` + server.ID + `","mode":"allow"},{"server_id":"` + server.ID + `","tool_name":"read_items","mode":"deny"}]}`
	// The source workspace-editor route does not additionally require configure
	// authority over each referenced server, even under its owner-only policy.
	response := f.request(t, "editor", "PUT", path, body)
	if response.Code != 204 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = f.request(t, "viewer", "GET", path, "")
	if response.Code != 200 || strings.TrimSpace(response.Body.String()) != "[]" {
		t.Fatal(response.Code, response.Body.String())
	}
	for _, invalid := range []string{`{"entries":[{"server_id":"` + server.ID + `","mode":"allow"},{"server_id":"` + server.ID + `","mode":"invalid"}]}`, `{"entries":[{"server_id":"missing","mode":"allow"}]}`} {
		response = f.request(t, "editor", "PUT", path, invalid)
		if response.Code != 400 && response.Code != 404 {
			t.Fatal(response.Code, response.Body.String())
		}
		rows, err := mcprepo.NewAllowlist(f.store).ListForWorkspace(ctx, "ws")
		if err != nil || len(rows) != 2 {
			t.Fatal("validation changed old rows", len(rows), err)
		}
	}
	policyRepo := access.NewResourceAccessRepo(f.store)
	policy, err := policyRepo.GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "discover", SubjectKind: access.SubjectUser, SubjectID: "viewer", Effect: access.Allow, Operations: []string{"discover"}, GrantableOperations: []string{}})
	if _, err = policyRepo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}
	response = f.request(t, "viewer", "GET", path, "")
	var rows []mcp.AllowlistEntry
	if err = json.Unmarshal(response.Body.Bytes(), &rows); err != nil || response.Code != 200 || len(rows) != 2 {
		t.Fatal(response.Code, response.Body.String(), err)
	}
	if response = f.request(t, "viewer", "PUT", path, `{"entries":[]}`); response.Code != 403 {
		t.Fatal("viewer replaced allowlist", response.Code)
	}
	if response = f.request(t, "outsider", "GET", path, ""); response.Code != 403 {
		t.Fatal("outsider read allowlist", response.Code)
	}
}
