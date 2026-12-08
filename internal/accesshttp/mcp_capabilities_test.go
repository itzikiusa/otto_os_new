package accesshttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"otto/internal/access"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/workspaces"
)

func TestMountedLegacyMCPInvokeCapabilityRequiresReachableEditor(t *testing.T) {
	ctx := t.Context()
	f := setup(t)
	const home, viewer, editor = "fixture-home", "fixture-shared-a", "fixture-shared-z"
	for _, ws := range []string{home, viewer, editor} {
		if _, err := f.s.Writer.ExecContext(ctx, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES(?,?,?,'2026-01-01T00:00:00Z')`,
			ws, ws, t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	members := workspaces.New(f.s)
	if err := members.SetMember(ctx, viewer, f.alice.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	if err := f.grants.SetGrants(ctx, f.alice.ID, []access.Grant{{Feature: access.Mcp, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	registry := mcprepo.NewRegistry(f.s)
	server, err := registry.Create(ctx, mcp.NewServerRow{WorkspaceID: home, Name: "saved fixture", Transport: "stdio",
		Command: "/fixture/never-execute", InjectionRisk: "low", DefaultToolAccess: "allow", Enabled: true, CreatedBy: f.root.ID})
	if err != nil {
		t.Fatal(err)
	}
	shares := []string{viewer, editor}
	if _, err := registry.Update(ctx, server.ID, mcprepo.ServerPatch{Scope: &mcprepo.ScopePatch{SharedWorkspaceIDs: &shares, Owner: true}}); err != nil {
		t.Fatal(err)
	}
	policies := access.NewResourceAccessRepo(f.s)
	policy, err := policies.GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := policies.PutPolicy(ctx, access.LegacyPolicy(access.MCPServer, server.ID), policy.Revision, access.AccessActor{RealUserID: f.root.ID}); err != nil {
		t.Fatal(err)
	}
	const tool = "read_fixture"
	if err := mcprepo.NewTools(f.s).UpsertDiscovered(ctx, server.ID, []mcp.DiscoveredTool{{Name: tool, RiskLabel: "read", InjectionRisk: "low"}}); err != nil {
		t.Fatal(err)
	}

	check := func(wantInvoke bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/access/mcp_server/"+server.ID+"/capabilities?child="+tool, nil)
		req.Header.Set("Authorization", "Bearer "+f.token["alice"])
		response := httptest.NewRecorder()
		f.h.ServeHTTP(response, req)
		var got EffectiveAccess
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &got) != nil ||
			got.UserID != f.alice.ID || !got.Operations["discover"].Allowed || got.Operations["invoke"].Allowed != wantInvoke ||
			got.Operations["configure"].Allowed || got.Operations["manage_access"].Allowed {
			t.Fatalf("unexpected legacy capabilities with invoke=%v, status %d: %s", wantInvoke, response.Code, response.Body)
		}
	}
	check(false)
	if err := members.SetMember(ctx, editor, f.alice.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := members.RemoveMember(ctx, editor, f.alice.ID); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := members.SetMember(ctx, home, f.alice.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	check(true)
}
