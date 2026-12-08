package mcprepo

import (
	"context"
	"otto/internal/mcp"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"testing"
)

var bg = context.Background()

func ptr[T any](v T) *T { return &v }
func fixture(t *testing.T) *state.Store {
	t.Helper()
	store, err := featureTemplate.Clone(bg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u','u','synthetic','U',0,'2026-01-01T00:00:00+00:00')`, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','fixture','/outside/any/workspace','2026-01-01T00:00:00+00:00')`} {
		if _, err := store.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return store
}
func serverInput() mcp.NewServerRow {
	return mcp.NewServerRow{WorkspaceID: "ws", Name: "test", Transport: "stdio", Command: "echo", Args: []string{"hi"}, Env: map[string]string{}, Headers: map[string]string{}, InjectionRisk: "medium", DefaultToolAccess: "allow", Enabled: true, CreatedBy: "u"}
}
func createServer(t *testing.T, repo *Registry) mcp.ServerDetail {
	t.Helper()
	value, err := repo.Create(bg, serverInput())
	if err != nil {
		t.Fatal(err)
	}
	return value
}
func discovered(name, risk, description string) mcp.DiscoveredTool {
	return mcp.DiscoveredTool{Name: name, Description: &description, InputSchema: map[string]any{"type": "object"}, Annotations: map[string]any{}, RiskLabel: risk, InjectionRisk: "low", Mutating: risk != "read"}
}
func TestSourceRegistryAugmentedColumnsAndAtomicUpdate(t *testing.T) {
	store := fixture(t)
	repo := NewRegistry(store)
	server := createServer(t, repo)
	if server.Transport != "stdio" || server.HealthStatus != "unknown" || !server.Managed || server.HasSecret {
		t.Fatal(server)
	}
	env := map[string]string{"K": "v"}
	updated, err := repo.Update(bg, server.ID, ServerPatch{Description: ptr("desc"), Env: &env, Enabled: ptr(false)})
	if err != nil || updated.Description == nil || *updated.Description != "desc" || updated.Env["K"] != "v" || updated.Enabled || updated.Name != "test" || updated.Command != "echo" || len(updated.Args) != 1 || updated.Args[0] != "hi" || updated.URL != nil {
		t.Fatal(updated, err)
	}
	if _, err = repo.Update(bg, server.ID, ServerPatch{Name: ptr("first")}); err != nil {
		t.Fatal(err)
	}
	other := createServer(t, repo)
	if _, err = repo.Update(bg, other.ID, ServerPatch{Name: ptr("first"), Command: ptr("rm")}); err == nil {
		t.Fatal("duplicate name did not reject whole update")
	}
	after, err := repo.Get(bg, other.ID)
	if err != nil || after.Name != "test" || after.Command != "echo" {
		t.Fatal(after, err)
	}
	if err := repo.SetSecretMeta(bg, server.ID, ptr("opaque-reference"), []string{"TOKEN"}, []string{"X-API-Key"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetHealth(bg, server.ID, "healthy", ptr(int64(8)), nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetToolsMeta(bg, server.ID, 2); err != nil {
		t.Fatal(err)
	}
	after, err = repo.Get(bg, server.ID)
	if err != nil || !after.HasSecret || len(after.SecretEnvKeys) != 1 || after.HealthStatus != "healthy" || after.HealthLatencyMS == nil || *after.HealthLatencyMS != 8 || after.ToolsCount != 2 {
		t.Fatal(after, err)
	}
	if rows, err := repo.ListForWorkspace(bg, "ws"); err != nil || len(rows) != 2 || rows[0].Name != "first" {
		t.Fatal(rows, err)
	}
	if err := repo.Delete(bg, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(bg, other.ID); err == nil {
		t.Fatal("deleted row found")
	}
}
func TestSourceRediscoveryPinsOnlyHumanRiskAndKeepsPermissions(t *testing.T) {
	store := fixture(t)
	registry := NewRegistry(store)
	server := createServer(t, registry)
	tools := NewTools(store)
	if err := tools.UpsertDiscovered(bg, server.ID, []mcp.DiscoveredTool{discovered("pinned", "read", "v1"), discovered("free", "read", "v1"), discovered("gone", "read", "v1")}); err != nil {
		t.Fatal(err)
	}
	pinned, err := tools.GetByName(bg, server.ID, "pinned")
	if err != nil || pinned.RiskOverridden {
		t.Fatal(pinned, err)
	}
	pinned, err = tools.Patch(bg, pinned.ID, ToolPatch{RiskLabel: ptr("dangerous"), Enabled: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if err = tools.UpsertDiscovered(bg, server.ID, []mcp.DiscoveredTool{discovered("pinned", "read", "v2"), discovered("free", "write", "v2")}); err != nil {
		t.Fatal(err)
	}
	pinned, err = tools.GetByName(bg, server.ID, "pinned")
	if err != nil || pinned.RiskLabel != "dangerous" || !pinned.RiskOverridden || pinned.Enabled || pinned.Description == nil || *pinned.Description != "v2" {
		t.Fatal(pinned, err)
	}
	free, err := tools.GetByName(bg, server.ID, "free")
	if err != nil || free.RiskLabel != "write" || free.RiskOverridden {
		t.Fatal(free, err)
	}
	if all, err := tools.ListForServer(bg, server.ID); err != nil || len(all) != 3 {
		t.Fatal("transiently missing tools removed", all, err)
	}
}
func TestSourceToolPatchOmissionAndDangerousDefault(t *testing.T) {
	store := fixture(t)
	server := createServer(t, NewRegistry(store))
	repo := NewTools(store)
	if err := repo.UpsertDiscovered(bg, server.ID, []mcp.DiscoveredTool{discovered("t", "dangerous", "d")}); err != nil {
		t.Fatal(err)
	}
	tool, err := repo.GetByName(bg, server.ID, "t")
	if err != nil || !tool.RequireApproval {
		t.Fatal(tool, err)
	}
	tool, err = repo.Patch(bg, tool.ID, ToolPatch{Enabled: ptr(false)})
	if err != nil || tool.Enabled || !tool.RequireApproval || tool.RiskLabel != "dangerous" || tool.InjectionRisk != "low" || tool.RiskOverridden {
		t.Fatal(tool, err)
	}
	tool, err = repo.Patch(bg, tool.ID, ToolPatch{InjectionRisk: ptr("high")})
	if err != nil || tool.InjectionRisk != "high" || !tool.RiskOverridden || tool.Enabled {
		t.Fatal(tool, err)
	}
}

func TestSourceRegistryMalformedTypedJSONFallsBackEntireCollection(t *testing.T) {
	store := fixture(t)
	repo := NewRegistry(store)
	server := createServer(t, repo)
	for _, args := range []string{`["valid",null]`, `["\ud800"]`, `null`, `{"not":"array"}`} {
		if _, err := store.Writer.Exec(`UPDATE mcp_servers SET args_json=? WHERE id=?`, args, server.ID); err != nil {
			t.Fatal(err)
		}
		value, err := repo.Get(bg, server.ID)
		if err != nil || len(value.Args) != 0 || value.Args == nil {
			t.Fatalf("source Vec<String> parse fallback changed: args=%v err=%v", value.Args, err)
		}
	}
}

func TestSourceAllowlistDenyFirstAndAtomicReplacement(t *testing.T) {
	store := fixture(t)
	server := createServer(t, NewRegistry(store))
	repo := NewAllowlist(store)
	entries := []mcp.NewAllowlistEntry{{ServerID: server.ID, Mode: "allow"}, {ServerID: server.ID, ToolName: ptr("danger"), Mode: "deny"}}
	if err := repo.ReplaceForWorkspace(bg, "ws", entries, "u"); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.Resolve(bg, "ws", server.ID, "safe"); err != nil || got == nil || *got != "allow" {
		t.Fatal(got, err)
	}
	if got, err := repo.Resolve(bg, "ws", server.ID, "danger"); err != nil || got == nil || *got != "deny" {
		t.Fatal(got, err)
	}
	if got, err := repo.Resolve(bg, "different", server.ID, "danger"); err != nil || got != nil {
		t.Fatal(got, err)
	}
	bad := append(entries, mcp.NewAllowlistEntry{ServerID: "missing", Mode: "allow"})
	if err := repo.ReplaceForWorkspace(bg, "ws", bad, "u"); err == nil {
		t.Fatal("foreign key failure not surfaced")
	}
	if rows, err := repo.ListForWorkspace(bg, "ws"); err != nil || len(rows) != 2 {
		t.Fatal("failed replacement lost original rows", rows, err)
	}
}
func TestSourcePolicyUpdatePreservesOmittedFieldsAndApplicability(t *testing.T) {
	store := fixture(t)
	repo := NewPolicies(store)
	value, err := repo.Create(bg, mcp.NewPolicy{WorkspaceID: ptr("ws"), Name: "block writes", Enabled: true, Priority: 5, Match: map[string]any{"risk": "write"}, Effect: "deny", Reason: ptr("no writes"), CreatedBy: "u"})
	if err != nil {
		t.Fatal(err)
	}
	value, err = repo.Update(bg, value.ID, PolicyPatch{Enabled: ptr(false)})
	if err != nil || value.Enabled || value.Name != "block writes" || value.Priority != 5 || value.Effect != "deny" || value.Reason == nil || *value.Reason != "no writes" || testPolicyField(value.Match, "risk") != "write" {
		t.Fatal(value, err)
	}
	value, err = repo.Update(bg, value.ID, PolicyPatch{Name: ptr("renamed"), Priority: ptr(int64(9))})
	if err != nil || value.Enabled || value.Name != "renamed" || value.Priority != 9 || value.Effect != "deny" {
		t.Fatal(value, err)
	}
	if _, err := repo.Create(bg, mcp.NewPolicy{Name: "global", Enabled: true, Priority: 20, Effect: "allow", CreatedBy: "u"}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(bg, mcp.NewPolicy{WorkspaceID: ptr("ws"), Name: "local", Enabled: true, Priority: 10, Effect: "deny", CreatedBy: "u"}); err != nil {
		t.Fatal(err)
	}
	rules, err := repo.ListApplicable(bg, "ws")
	if err != nil || len(rules) != 2 || rules[0].Name != "local" || rules[1].Name != "global" {
		t.Fatal(rules, err)
	}
	rules, err = repo.ListApplicable(bg, "other")
	if err != nil || len(rules) != 1 || rules[0].Name != "global" {
		t.Fatal(rules, err)
	}
	if err := repo.Delete(bg, value.ID); err != nil {
		t.Fatal(err)
	}
}

func testPolicyField(value any, key string) any {
	if object, ok := value.(*orderedjson.Object); ok {
		v, _ := object.Get(key)
		return v
	}
	object, _ := value.(map[string]any)
	return object[key]
}
