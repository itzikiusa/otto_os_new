package mcphttp

import (
	"net/http"
	"testing"

	"otto/internal/access"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
)

func TestMountedMCPApprovalDecisionUsesRecordedWorkspace(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	server := createServer(t, f)
	const destination = "destination"
	if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES(?,?,?,'2026-01-01T00:00:00Z')`,
		destination, destination, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,'outsider','viewer')`,
		destination); err != nil {
		t.Fatal(err)
	}
	registry := mcprepo.NewRegistry(f.store)
	setShares := func(ids []string) {
		t.Helper()
		if _, err := registry.Update(ctx, server.ID, mcprepo.ServerPatch{Scope: &mcprepo.ScopePatch{SharedWorkspaceIDs: &ids, Owner: true}}); err != nil {
			t.Fatal(err)
		}
	}
	setShares([]string{destination})

	resources := access.NewResourceAccessRepo(f.store)
	policy, err := resources.GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	tool := "fixture_read"
	for _, actor := range []string{"editor", "outsider"} {
		policy.Rules = append(policy.Rules, access.AccessRule{ID: "approval-" + actor, SubjectKind: access.SubjectUser,
			SubjectID: actor, Effect: access.Allow, Operations: []string{"discover", "approve"}, Children: &[]string{tool}})
	}
	if _, err := resources.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}

	approvals := mcprepo.NewApprovals(f.store)
	create := func(workspace *string) string {
		t.Helper()
		row, err := approvals.Create(ctx, mcp.NewApproval{WorkspaceID: workspace, ServerID: &server.ID, Tool: &tool,
			Kind: "tool_call", Title: "Inert fixture approval", ArgsRedactedJSON: "{}"})
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	decide := func(actor, id string, status int) {
		t.Helper()
		response := f.request(t, actor, http.MethodPost, "/api/v1/mcp/approvals/"+id+"/decide", `{"approved":true}`)
		if response.Code != status {
			t.Fatalf("ordinary approval decision for %s returned %d, want %d: %s", actor, response.Code, status, response.Body.String())
		}
	}
	check := func(id, status, actor string) {
		t.Helper()
		row, err := approvals.Get(ctx, id)
		if err != nil || row.Status != status || (actor == "" && row.DecidedBy != nil) ||
			(actor != "" && (row.DecidedBy == nil || *row.DecidedBy != actor)) {
			t.Fatalf("unexpected status or deciding actor: status=%s err=%v", row.Status, err)
		}
	}
	scope := destination
	shared := create(&scope)
	decide("editor", shared, http.StatusForbidden)
	check(shared, "pending", "")
	decide("outsider", shared, http.StatusOK)
	check(shared, "approved", "outsider")

	legacy := create(nil)
	decide("editor", legacy, http.StatusOK)
	check(legacy, "approved", "editor")

	revoked := create(&scope)
	setShares([]string{})
	decide("root", revoked, http.StatusForbidden)
	check(revoked, "pending", "")
}
