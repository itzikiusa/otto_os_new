package mcphttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"strings"
	"testing"
	"time"
)

func TestSourceApprovalHTTPCountUncappedWorkspaceAndLiveVisibility(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	server := createServer(t, f)
	ctx := context.Background()
	repo := mcprepo.NewApprovals(f.store)
	ws := "ws"
	for i := 0; i < 201; i++ {
		if _, err := repo.Create(ctx, mcp.NewApproval{WorkspaceID: &ws, Kind: "tool", Title: "fixture", ArgsRedactedJSON: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.Create(ctx, mcp.NewApproval{WorkspaceID: &ws, Kind: "tool", ServerID: &server.ID, Title: "hidden", ArgsRedactedJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	// Source limits the ledger to200 before hiding the newest server row.
	response := f.request(t, "viewer", "GET", "/api/v1/mcp/approvals?status=pending", "")
	var rows []mcp.ApprovalRow
	if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil || response.Code != 200 || len(rows) != 199 {
		t.Fatal(response.Code, len(rows), err)
	}
	response = f.request(t, "viewer", "GET", "/api/v1/mcp/approvals/count?status=pending", "")
	var count struct {
		Count int64 `json:"count"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &count); err != nil || response.Code != 200 || count.Count != 201 {
		t.Fatal(response.Code, response.Body.String(), err)
	}
	response = f.request(t, "root", "GET", "/api/v1/mcp/approvals/count?status=pending", "")
	if err := json.Unmarshal(response.Body.Bytes(), &count); err != nil || count.Count != 202 {
		t.Fatal(response.Body.String(), err)
	}
	response = f.request(t, "outsider", "GET", "/api/v1/mcp/approvals/count", "")
	if err := json.Unmarshal(response.Body.Bytes(), &count); err != nil || count.Count != 0 {
		t.Fatal(response.Body.String(), err)
	}
}

func TestMountedSharedMCPApprovalListAndCountUseRecordedWorkspace(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	server := createServer(t, f)
	for _, ws := range []string{"shared-first", "shared-second", "unshared"} {
		if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES(?,?,?,'2026-01-01T00:00:00Z')`,
			ws, ws, t.TempDir()); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,'outsider','viewer')`, ws); err != nil {
			t.Fatal(err)
		}
	}
	shares := []string{"shared-first", "shared-second"}
	if _, err := mcprepo.NewRegistry(f.store).Update(ctx, server.ID, mcprepo.ServerPatch{Scope: &mcprepo.ScopePatch{SharedWorkspaceIDs: &shares, Owner: true}}); err != nil {
		t.Fatal(err)
	}
	repo := access.NewResourceAccessRepo(f.store)
	policy, err := repo.GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	allowedTool := []string{"fixture_read"}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "shared-read", SubjectKind: access.SubjectUser, SubjectID: "outsider",
		Effect: access.Allow, Operations: []string{"discover"}, Children: &allowedTool})
	if _, err := repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}
	approvals := mcprepo.NewApprovals(f.store)
	create := func(ws, tool string) string {
		t.Helper()
		row, err := approvals.Create(ctx, mcp.NewApproval{WorkspaceID: &ws, ServerID: &server.ID, Tool: &tool,
			Kind: "tool_call", Title: "Fixture approval", ArgsRedactedJSON: "{}"})
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	first := create("shared-first", "fixture_read")
	second := create("shared-second", "fixture_read")
	create("unshared", "fixture_read")
	create("shared-second", "fixture_private")
	check := func(want ...string) {
		t.Helper()
		response := f.request(t, "outsider", http.MethodGet, "/api/v1/mcp/approvals?status=pending", "")
		var rows []mcp.ApprovalRow
		if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil || response.Code != http.StatusOK || len(rows) != len(want) {
			t.Fatal("unexpected shared approval rows", response.Code, response.Body.String(), err)
		}
		seen := map[string]bool{}
		for _, row := range rows {
			seen[row.ID] = true
		}
		for _, id := range want {
			if !seen[id] {
				t.Fatal("approval from reachable workspace was hidden", id)
			}
		}
		response = f.request(t, "outsider", http.MethodGet, "/api/v1/mcp/approvals/count?status=pending", "")
		var count struct {
			Count int `json:"count"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &count); err != nil || response.Code != http.StatusOK || count.Count != len(want) {
			t.Fatal("shared pending count disagreed with the inbox", response.Code, response.Body.String(), err)
		}
	}
	check(first, second)
	if _, err := f.store.Writer.ExecContext(ctx, `DELETE FROM workspace_members WHERE workspace_id='shared-first' AND user_id='outsider'`); err != nil {
		t.Fatal(err)
	}
	check(second)
}

func TestSourceApprovalHTTPHumanAndImpersonationSeparation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	repo := mcprepo.NewApprovals(f.store)
	ws, root, agent := "ws", "root", "agent"
	makeApproval := func(kind string) mcp.ApprovalRow {
		t.Helper()
		a, err := repo.Create(ctx, mcp.NewApproval{WorkspaceID: &ws, Kind: "tool", Title: "fixture", ArgsRedactedJSON: "{}", RequestedBy: &root, RequestedByKind: &kind})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	human := makeApproval("ui")
	if response := f.request(t, "root", "POST", "/api/v1/mcp/approvals/"+human.ID+"/decide", `{"approved":true}`); response.Code != 400 {
		t.Fatal("human self approval", response.Code, response.Body.String())
	}
	raised := makeApproval("agent")
	if _, err := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('agent','ws','agent','shell','Fixture','running','/outside','root','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	token, _, err := auth.New(f.store).IssueSessionAPIToken(ctx, root, agent)
	if err != nil {
		t.Fatal(err)
	}
	f.tokens[agent] = token
	response := f.request(t, agent, "POST", "/api/v1/mcp/approvals/"+raised.ID+"/decide", `{"approved":true}`)
	if response.Code != 403 || !strings.Contains(response.Body.String(), "person signed in") {
		t.Fatal("managed token approved own request", response.Code, response.Body.String())
	}
	response = f.request(t, agent, "POST", "/api/v1/mcp/approvals/"+raised.ID+"/decide", "{")
	if response.Code != 400 {
		t.Fatal("approval JSON extraction lost precedence", response.Code, response.Body.String())
	}
	pending, err := repo.Get(ctx, raised.ID)
	if err != nil || pending.Status != "pending" || pending.DecidedBy != nil {
		t.Fatal("refused decisions changed the fixture row", err)
	}
	token, err = auth.New(f.store).IssueImpersonationToken(ctx, root, "editor", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	f.tokens["impersonated"] = token
	response = f.request(t, "impersonated", "POST", "/api/v1/mcp/approvals/"+human.ID+"/decide", `{"approved":true}`)
	if response.Code != 403 || !strings.Contains(response.Body.String(), "impersonation") {
		t.Fatal(response.Code, response.Body.String())
	}
	response = f.request(t, "root", "POST", "/api/v1/mcp/approvals/"+raised.ID+"/decide", `{"approved":true,"note":"person approved"}`)
	var row mcp.ApprovalRow
	if err = json.Unmarshal(response.Body.Bytes(), &row); err != nil || response.Code != 200 || row.Status != "approved" || row.DecidedBy == nil || *row.DecidedBy != root {
		t.Fatal(response.Code, response.Body.String(), err)
	}
	if response = f.request(t, "root", "POST", "/api/v1/mcp/approvals/"+raised.ID+"/decide", `{"approved":false}`); response.Code != 409 {
		t.Fatal("approval decided twice", response.Code, response.Body.String())
	}
}
