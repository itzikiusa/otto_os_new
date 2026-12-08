package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workflows"
	"otto/internal/workspaces"
)

func TestIntegratedWorkflowsRecentInboxNormalRoute(t *testing.T) {
	t.Parallel()
	t.Run("fresh Go profile", func(t *testing.T) {
		verifyMountedWorkflowRunHistory(t, integrated(t, nil), false)
	})
	t.Run("adopted signed release profile", func(t *testing.T) {
		ctx := context.Background()
		path := filepath.Join(t.TempDir(), "otto.db")
		ledger := seedMCPReleaseProfile(t, path, func(*sql.Tx) error { return nil })
		store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		options := privateFixtureBootOptions(t)
		options.apiOrigin = "http://" + listener.Addr().String()
		app, err := newApplication(ctx, store, options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		verifyMountedWorkflowRunHistory(t, &bootFixture{app: app, store: store, options: options}, true)
		if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
			t.Fatal("Inbox changed the signed release ledger")
		}
	})
}

func verifyMountedWorkflowRunHistory(t *testing.T, f *bootFixture, adopted bool) {
	t.Helper()
	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "fixture-inbox-owner", true)
	editor, editorToken := seedAccount(t, f, "fixture-inbox-member", false)
	outsider, outsiderToken := seedAccount(t, f, "fixture-inbox-outsider", false)
	for _, id := range []string{editor.ID, outsider.ID} {
		if err := access.NewGrantsRepo(f.store).SetGrants(ctx, id, []access.Grant{{Feature: access.Workflows, Capability: access.View}}); err != nil {
			t.Fatal(err)
		}
	}
	workspacesRepo := workspaces.New(f.store)
	ws, err := workspacesRepo.Create(ctx, "Inbox workspace", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := workspacesRepo.Create(ctx, "Other private workspace", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.ExecContext(ctx, "INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,'viewer')", ws.ID, editor.ID); err != nil {
		t.Fatal(err)
	}
	route := "/api/v1/workspaces/" + ws.ID + "/workflow-runs"
	page := func(query string) map[string]any {
		t.Helper()
		return mountedWorkflowDecode[map[string]any](t, call(t, f.app.handler, http.MethodGet, route+query, "", editorToken, nil))
	}
	empty := page("?limit=30")
	if !reflect.DeepEqual(empty, map[string]any{"items": []any{}}) {
		t.Fatalf("native Inbox cannot render empty page: %v", empty)
	}

	store := workflows.NewStore(f.store)
	makeRun := func(workspace, name, status, input string) workflows.WorkflowRun {
		t.Helper()
		graph := workflows.Graph{Nodes: []workflows.Node{{ID: "fixture", Kind: "log", Name: "Saved step"}}, Edges: []workflows.Edge{}}
		wf, err := store.Create(ctx, workspace, name, "", "", graph, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		run, err := store.CreateRun(ctx, wf.ID, workspace, json.RawMessage(input), &editor.ID)
		if err != nil {
			t.Fatal(err)
		}
		nodes := []workflows.NodeRunState{{NodeID: "fixture", Status: workflows.NodeRunning}}
		if _, err := store.UpdateRun(ctx, run.ID, workflows.RunStatus(status), nodes, nil, status != "running"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Writer.ExecContext(ctx,
			"UPDATE workflow_runs SET started_at='2025-12-01T09:00:00Z',finished_at=CASE WHEN status='running' THEN NULL ELSE '2025-12-01T09:00:02Z' END,waiting_approval=status='running' WHERE id=?",
			run.ID); err != nil {
			t.Fatal(err)
		}
		return run
	}
	succeeded := makeRun(ws.ID, "Saved fixture report", "success", `{"msg":"Literal 100% docs_index","pr":"repo#7","pr_branch":"feature/docs","repos":[{"repo":"/fixture/repo"}],"payload":"private input body"}`)
	failed := makeRun(ws.ID, "Failed control", "error", `{"prompt":"Failed control"}`)
	active := makeRun(ws.ID, "Waiting control", "running", `{"prompt":"Waiting control"}`)
	editedGraph := workflows.Graph{Nodes: []workflows.Node{{ID: "fixture", Kind: "log", Name: "Edited step"}}, Edges: []workflows.Edge{}}
	if _, err := store.Update(ctx, active.WorkflowID, workflows.UpdateRequest{Graph: &editedGraph}); err != nil {
		t.Fatal(err)
	}
	makeRun(other.ID, "Other-workspace secret match", "success", `{"msg":"Literal 100%"}`)

	if adopted {
		if _, err := f.store.Writer.ExecContext(ctx, "UPDATE workflow_runs SET overview_json=json_object('rev',rev,'state','succeeded','headline','Saved overview') WHERE id=?", succeeded.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Writer.ExecContext(ctx, "UPDATE workflow_runs SET hold_json=json_object('kind','blocked') WHERE id=?", failed.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Writer.ExecContext(ctx, "UPDATE workflow_runs SET waiting_approval=0,attention=1 WHERE id=?", active.ID); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(doc map[string]any) []string {
		t.Helper()
		rows, ok := doc["items"].([]any)
		if !ok {
			t.Fatalf("missing items array: %v", doc)
		}
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.(map[string]any)["id"].(string))
		}
		return out
	}
	hit := page("?q=100%25+docs_index&status=success&workflow_id=" + url.QueryEscape(succeeded.WorkflowID))
	if got := ids(hit); !reflect.DeepEqual(got, []string{succeeded.ID}) {
		t.Fatalf("scanner escaped or scoped the search incorrectly: %v", got)
	}
	item := hit["items"].([]any)[0].(map[string]any)
	if item["workflow_name"] != "Saved fixture report" || item["message"] != "Literal 100% docs_index" ||
		item["duration_ms"] != float64(2000) || item["trigger"] != "manual" || item["repo"] != "repo" || item["pr"] != "repo#7" ||
		item["origin"].(map[string]any)["user_name"] != editor.Username {
		t.Fatalf("wrong inbox summary: %v", item)
	}
	overview, hasOverview := item["overview"].(map[string]any)
	if adopted != hasOverview || (adopted && overview["headline"] != "Saved overview") {
		t.Fatalf("wrong saved overview for profile: %v", item["overview"])
	}
	if len(ids(page("?q=10_%25"))) != 0 {
		t.Fatal("wildcards were interpreted as search syntax")
	}
	rowJSON, _ := json.Marshal(item)
	if strings.Contains(string(rowJSON), "private input body") || item["input"] != nil || item["nodes"] != nil {
		t.Fatal("compact summary exposed the input or node bodies")
	}
	wantAttention := []string{active.ID}
	if adopted {
		wantAttention = append(wantAttention, failed.ID)
		if wantAttention[0] < wantAttention[1] {
			wantAttention[0], wantAttention[1] = wantAttention[1], wantAttention[0]
		}
	}
	attention := page("?attention=1")
	if got := ids(attention); !reflect.DeepEqual(got, wantAttention) {
		t.Fatalf("wrong attention view: %v", attention)
	}
	activePage := page("?attention=1&status=running")
	if got := ids(activePage); !reflect.DeepEqual(got, []string{active.ID}) {
		t.Fatalf("wrong active attention view: %v", activePage)
	}
	activeRow := activePage["items"].([]any)[0].(map[string]any)
	if activeRow["current_step"] != "Saved step" {
		t.Fatalf("wrong saved active step: %v", activeRow)
	}
	first := page("?status=success,error&limit=1")
	next := first["next_cursor"].(string)
	firstIDs := ids(first)
	second := page("?status=success,error&limit=1&cursor=" + url.QueryEscape(next))
	secondIDs := ids(second)
	want := []string{succeeded.ID, failed.ID}
	if want[0] < want[1] {
		want[0], want[1] = want[1], want[0]
	}
	if !reflect.DeepEqual(append(firstIDs, secondIDs...), want) {
		t.Fatalf("keyset order was not start time then descending ID: %v %v", firstIDs, secondIDs)
	}
	if _, exists := second["next_cursor"]; exists {
		t.Fatal("last inbox page emitted a cursor")
	}
	status(t, call(t, f.app.handler, http.MethodGet, route+"?limit=30", "", outsiderToken, nil), http.StatusForbidden)
	status(t, call(t, f.app.handler, http.MethodGet, route+"?limit=30", "", "", nil), http.StatusUnauthorized)
	for _, malformed := range []string{"?cursor=bogus", "?status=unknown", "?limit=4294967296", "?attention=256", "?q=a&q=b"} {
		status(t, call(t, f.app.handler, http.MethodGet, route+malformed, "", ownerToken, nil), http.StatusBadRequest)
	}
}
