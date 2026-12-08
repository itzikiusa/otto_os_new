package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"otto/internal/automation"
	"otto/internal/workflows"
	"strings"
	"testing"
	"time"
)

// The real daemon adapters share one owner and the fixture's existing state,
// manager, registry and services. Only log/human-approval nodes are runnable:
// neither a provider nor an external process/network peer is needed.
func TestAutomationComposedOwnerRestartApprovesOriginalScheduledWorkflow(t *testing.T) {
	f := newAutomationHostFixture(t)
	f.runtime.Close()
	f.options.Workflows.Close()
	ctx := context.Background()
	compose := func(owner context.Context) (*workflowRuntime, *automationRuntime) {
		t.Helper()
		b := f.base
		w, err := composeWorkflows(owner, b.store, b.tokens, b.policy, b.manager, b.providers, b.bus, f.options.Usage, workflowHostOptions{Home: b.opts.Home, APIOrigin: b.opts.APIOrigin, Git: b.options.Git, GitOptions: b.options.GitOptions})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(w.Close)
		o := f.options
		o.Workflows = w
		a, err := composeAutomation(owner, b.store, b.tokens, b.policy, b.manager, b.providers, b.bus, o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		return w, a
	}
	owner, cancel := context.WithCancel(f.base.ctx)
	defer cancel()
	w, a := compose(owner)
	repo := automation.NewScheduledTasksRepo(f.base.store)
	wait := func(label string, predicate func() bool) {
		t.Helper()
		until := time.Now().Add(6 * time.Second)
		for !predicate() {
			if time.Now().After(until) {
				t.Fatal("timed out: " + label)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	graph := workflows.Graph{Nodes: []workflows.Node{{ID: "prefix", Kind: "log"}, {ID: "gate", Kind: "human_approval"}, {ID: "end", Kind: "log"}}, Edges: []workflows.Edge{{ID: "a", Source: "prefix", Target: "gate"}, {ID: "b", Source: "gate", Target: "end"}}}
	wf, err := w.store.Create(ctx, f.base.session.WorkspaceID, "composed restart approval", "", "", graph, f.base.usageHostFixture.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	input := automation.DefaultScheduledTask(wf.WorkspaceID, "composed once approval")
	input.Kind = "workflow"
	input.WorkflowID = &wf.ID
	input.CreatedBy = &f.base.usageHostFixture.owner.ID
	input.Schedule = json.RawMessage(`{"cadence":"once","run_at":"2000-01-01T00:00:00Z"}`)
	task, err := repo.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	// Tick exercises real due admission, durable handoff and StartAdmitted.
	if err = a.scheduled.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var parent automation.ScheduledTaskRun
	var child workflows.WorkflowRun
	wait("actual admitted workflow parked for human approval", func() bool {
		rows, e := repo.ListRuns(ctx, task.ID, 10)
		if e != nil {
			t.Fatal(e)
		}
		if len(rows) != 1 || rows[0].WorkflowRunID == nil {
			return false
		}
		parent = rows[0]
		child, e = w.store.GetRun(ctx, *parent.WorkflowRunID)
		if e != nil {
			t.Fatal(e)
		}
		return parent.Status == "running" && child.WaitingApproval && w.service.RuntimeCounts().Parked == 1
	})
	originalChildID, originalParentID := child.ID, parent.ID
	if len(child.Nodes) != 3 || child.Nodes[0].Status != workflows.NodeSuccess {
		t.Fatal("actual prefix was not executed before approval", child)
	}
	prefixBefore, err := json.Marshal(child.Nodes[0])
	if err != nil {
		t.Fatal(err)
	}
	// The daemon cancels the shared owner before closing/draining its engines.
	cancel()
	a.Close()
	w.Close()
	if got := w.service.RuntimeCounts(); got != (workflows.RuntimeCounts{}) {
		t.Fatal("old workflow drivers not joined", got)
	}
	if a.scheduled.ActiveRuns() != 0 {
		t.Fatal("old scheduled waiter not joined")
	}
	parent, err = repo.GetRun(ctx, originalParentID)
	if err != nil {
		t.Fatal(err)
	}
	if parent.Status != "running" || parent.FinishedAt != nil || parent.ReportPath != nil {
		t.Fatalf("owner stop settled original scheduled parent: %+v", parent)
	}
	child, err = w.store.GetRun(ctx, originalChildID)
	if err != nil {
		t.Fatal(err)
	}
	if child.Status == workflows.RunCanceled || child.Status == workflows.RunError || child.Status == workflows.RunSuccess {
		t.Fatal("owner stop destroyed approval recovery", child)
	}
	current, err := repo.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.LastRunAt != nil {
		t.Fatal("owner stop consumed once occurrence", current)
	}

	nextOwner, nextCancel := context.WithCancel(f.base.ctx)
	defer nextCancel()
	nextW, nextA := compose(nextOwner)
	resumed, settled, err := nextW.service.Recover(ctx)
	if err != nil || resumed != 1 || settled != 0 {
		t.Fatal("actual workflow recovery lost original child", resumed, settled, err)
	}
	if err = nextW.service.ResumeQueued(ctx); err != nil {
		t.Fatal(err)
	}
	reaped, attached, err := nextA.scheduled.ReapInterrupted(ctx)
	if err != nil || reaped != 0 || attached != 1 {
		t.Fatal("scheduled recovery did not reattach original parent", reaped, attached, err)
	}
	wait("same child reparked after actual driver recovery", func() bool {
		row, e := nextW.store.GetRun(ctx, originalChildID)
		if e != nil {
			t.Fatal(e)
		}
		return row.WaitingApproval && nextW.service.RuntimeCounts().Parked == 1
	})
	// Approve through the actual authenticated transport, with the original ID.
	response := usageHostRequest(nextW, "POST", "/api/v1/workflow-runs/"+originalChildID+"/approve", `{"node_id":"gate","approved":true,"note":"approve original after restart"}`, f.base.token)
	status(t, response, 200)
	wait("original child and scheduled waiter complete", func() bool {
		row, e := repo.GetRun(ctx, originalParentID)
		if e != nil {
			t.Fatal(e)
		}
		parent = row
		return row.Status == "ok" && nextA.scheduled.ActiveRuns() == 0
	})
	child, err = nextW.store.GetRun(ctx, originalChildID)
	if err != nil {
		t.Fatal(err)
	}
	if child.Status != workflows.RunSuccess || child.WaitingApproval {
		t.Fatal("actual approval did not finish original driver", child)
	}
	prefixAfter, err := json.Marshal(child.Nodes[0])
	if err != nil || !bytes.Equal(prefixBefore, prefixAfter) {
		t.Fatal("restart re-executed or replaced the successful prefix", err)
	}
	for _, node := range child.Nodes {
		if node.Status != workflows.NodeSuccess {
			t.Fatal("original graph did not finish", node)
		}
	}
	if parent.WorkflowRunID == nil || *parent.WorkflowRunID != originalChildID || parent.FinishedAt == nil || parent.ReportPath == nil || parent.ReportHash == nil || parent.Error != nil || parent.Attempts != 1 {
		t.Fatal("recovered original handoff was not successfully reported", parent)
	}
	report, err := os.ReadFile(*parent.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(report), originalChildID) || !strings.Contains(string(report), "**Success**") || !strings.Contains(string(report), "`end` — Success") {
		t.Fatal("report does not describe original successful workflow")
	}
	info, err := os.Stat(*parent.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	current, err = repo.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.LastRunAt == nil || current.LastStatus == nil || *current.LastStatus != "ok" {
		t.Fatal("successful completion did not settle once cursor", current)
	}
	cursor := *current.LastRunAt
	// Repeated real recovery/scans must neither reattach a terminal run nor
	// replay the once occurrence, create another child or rewrite its report.
	for range 2 {
		resumed, settled, err = nextW.service.Recover(ctx)
		if err != nil || resumed != 0 || settled != 0 {
			t.Fatal("terminal child recovered again", resumed, settled, err)
		}
		reaped, attached, err = nextA.scheduled.ReapInterrupted(ctx)
		if err != nil || reaped != 0 || attached != 0 {
			t.Fatal("terminal parent reattached again", reaped, attached, err)
		}
		if err = nextA.scheduled.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, check := range []struct{ query, id string }{{"SELECT count(*) FROM workflow_runs WHERE workflow_id=?", wf.ID}, {"SELECT count(*) FROM scheduled_task_runs WHERE task_id=?", task.ID}} {
		var count int
		if err = f.base.store.Reader.QueryRowContext(ctx, check.query, check.id).Scan(&count); err != nil || count != 1 {
			t.Fatal("replayed original handoff", count, err)
		}
	}
	after, err := repo.Get(ctx, task.ID)
	if err != nil || after.LastRunAt == nil || *after.LastRunAt != cursor {
		t.Fatal("once cursor changed after terminal replay checks", after, err)
	}
	again, err := repo.GetRun(ctx, originalParentID)
	if err != nil || again.ReportPath == nil || *again.ReportPath != *parent.ReportPath || again.ReportHash == nil || *again.ReportHash != *parent.ReportHash || again.FinishedAt == nil || *again.FinishedAt != *parent.FinishedAt {
		t.Fatal("original completion changed after recovery", again, err)
	}
	afterReport, err := os.ReadFile(*parent.ReportPath)
	if err != nil || !bytes.Equal(report, afterReport) {
		t.Fatal("report changed after terminal replay checks", err)
	}
	afterInfo, err := os.Stat(*parent.ReportPath)
	if err != nil || !afterInfo.ModTime().Equal(info.ModTime()) {
		t.Fatal("terminal report was rewritten", err)
	}
}
