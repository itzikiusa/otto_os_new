//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/gitservice"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

// A closed actual shared Review runtime must refuse before Git or provider
// startup. This is concrete pointer/authority evidence, not a fake executor.
func TestIntegratedWorkflowReviewBorrowsActualClosedRuntime(t *testing.T) {
	f := integrated(t, nil)
	encode := func(v any) json.RawMessage {
		raw, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return raw
	}
	if f.app.review == nil || f.app.review.runtime == nil {
		t.Fatal("actual application Review owner missing")
	}
	if e := f.app.review.runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	owner, token := seedAccount(t, f, "workflow-review-borrow", true)
	root := t.TempDir()
	ws, e := workspaces.New(f.store).Create(context.Background(), "Review borrow", root, owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	repo, e := gitservice.NewStore(f.store).CreateRepo(context.Background(), gitservice.NewRepo{WorkspaceID: ws.ID, Name: "owned non-Git directory", Path: root})
	if e != nil {
		t.Fatal(e)
	}
	graph := workflows.Graph{Nodes: []workflows.Node{{ID: "review", Kind: "review_run", Params: encode(map[string]any{"repo_id": repo.ID, "worktree_path": root, "base": "main"})}}}
	body := encode(map[string]any{"name": "borrowed closed Review", "graph": graph})
	wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/workflows", string(body), token, nil))
	run := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+wf.ID+"/run", `{}`, token, nil))
	got := mountedWorkflowWait(t, f, run.ID, func(r workflows.WorkflowRun) bool { return r.Status == workflows.RunError })
	if len(got.Nodes) != 1 || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "review runtime closed") {
		t.Fatal("actual borrowed Review refusal was not preserved", got)
	}
	if len(got.Nodes[0].ReviewIDs) != 0 || len(got.Nodes[0].Sessions) != 0 || f.app.sessions.LiveCount() != 0 {
		t.Fatal("closed Review admitted children", got)
	}
	entries, e := os.ReadDir(root)
	if e != nil || len(entries) != 0 {
		t.Fatal("closed Review performed repository work", entries, e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/workflow-runs/"+run.ID, "", token, nil), http.StatusOK)
}
