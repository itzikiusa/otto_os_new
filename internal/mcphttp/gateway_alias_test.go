//go:build !otto_mcp_provider_disabled

package mcphttp

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"otto/internal/access"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
)

func TestMountedGatewayListsEachLegacyAliasOnce(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	registry := mcprepo.NewRegistry(f.store)
	tools := mcprepo.NewTools(f.store)
	resources := access.NewResourceAccessRepo(f.store)
	create := func(name string, viewers []string, toolNames ...string) string {
		t.Helper()
		server, err := registry.Create(ctx, mcp.NewServerRow{WorkspaceID: "ws", Name: name,
			Transport: "stdio", Command: "/fixture/never-execute", Enabled: true, CreatedBy: "root",
			InjectionRisk: "medium", DefaultToolAccess: "allow"})
		if err != nil {
			t.Fatal(err)
		}
		catalog := make([]mcp.DiscoveredTool, 0, len(toolNames))
		for _, toolName := range toolNames {
			catalog = append(catalog, mcp.DiscoveredTool{Name: toolName, RiskLabel: "read", InjectionRisk: "low"})
		}
		if err := tools.UpsertDiscovered(ctx, server.ID, catalog); err != nil {
			t.Fatal(err)
		}
		policy, err := resources.GetLivePolicy(ctx, access.MCPServer, server.ID)
		if err != nil {
			t.Fatal(err)
		}
		policy.Mode = access.Enforced
		for _, user := range viewers {
			policy.Rules = append(policy.Rules, access.AccessRule{ID: "fixture-" + user,
				SubjectKind: access.SubjectUser, SubjectID: user, Effect: access.Allow, Operations: []string{"discover", "invoke"}})
		}
		if _, err := resources.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
			t.Fatal(err)
		}
		return server.ID
	}
	first := create("fixture", []string{"editor"}, "read__item")
	second := create("fixture__read", []string{"editor", "viewer"}, "item", "status")

	// Mount only the production gateway list route with fixture auth and state.
	// It does not need an outward runtime or an HTTP listener.
	f.handler.outward = &OutwardOptions{}
	f.handler.add(http.MethodGet, "/mcp/gateway/tools", f.handler.gatewayTools)
	type alias struct {
		Name     string `json:"name"`
		ServerID string `json:"server_id"`
		Tool     string `json:"tool"`
	}
	check := func(user string, want []alias) {
		t.Helper()
		response := f.request(t, user, http.MethodGet, "/api/v1/mcp/gateway/tools?workspace_id=ws", "")
		var result struct {
			Tools []alias `json:"tools"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil || !slices.Equal(result.Tools, want) {
			t.Fatalf("unexpected gateway aliases for %s, status %d: %s", user, response.Code, response.Body)
		}
	}
	const sharedAlias = "mcp__fixture__read__item"
	unique := alias{Name: "mcp__fixture__read__status", ServerID: second, Tool: "status"}
	check("editor", []alias{{Name: sharedAlias, ServerID: first, Tool: "read__item"}, unique})
	check("viewer", []alias{{Name: sharedAlias, ServerID: second, Tool: "item"}, unique})
	if f.handler.options.Service.PooledClients() != 0 {
		t.Fatal("listing opened a provider client")
	}
}
