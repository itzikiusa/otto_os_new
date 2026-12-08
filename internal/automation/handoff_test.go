package automation

import (
	"context"
	"encoding/json"
	"otto/internal/state"
	"otto/internal/workflows"
	"sync"
	"testing"
)

func workflowParent(t *testing.T) (*ScheduledTasksRepo, *state.Store, ScheduledTaskRun, workflows.Workflow) {
	t.Helper()
	r, s := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	run, e := r.AdmitRun(ctx, v, "manual")
	must(t, e)
	_, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES('u','private','none','2026-01-01T00:00:00Z')`)
	must(t, e)
	wf, e := workflows.NewStore(s).Create(ctx, "ws", "child", "", "", workflows.Graph{}, "u")
	must(t, e)
	return r, s, run, wf
}
func TestScheduledHandoffFailedLinkRollsBackChild(t *testing.T) {
	r, s, parent, wf := workflowParent(t)
	_, e := s.Writer.Exec(`CREATE TRIGGER fail_handoff BEFORE UPDATE OF workflow_run_id ON scheduled_task_runs BEGIN SELECT RAISE(ABORT,'private linkage failure'); END`)
	must(t, e)
	_, e = r.AdmitWorkflowHandoff(context.Background(), parent.ID, wf.ID, "ws", json.RawMessage("null"))
	if e == nil {
		t.Fatal("accepted trigger")
	}
	var n int
	must(t, s.Reader.QueryRow(`SELECT count(*) FROM workflow_runs`).Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}
func TestScheduledHandoffCancelFencesLateAdmission(t *testing.T) {
	r, s, parent, wf := workflowParent(t)
	ctx := context.Background()
	stopped, e := r.CancelHandoff(ctx, parent.ID)
	must(t, e)
	if stopped.Status != "canceled" {
		t.Fatal(stopped)
	}
	_, e = r.AdmitWorkflowHandoff(ctx, parent.ID, wf.ID, "ws", json.RawMessage("null"))
	if e == nil {
		t.Fatal("accepted stopped parent")
	}
	var n int
	must(t, s.Reader.QueryRow(`SELECT count(*) FROM workflow_runs`).Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}
func TestScheduledHandoffCancelObservesAdmittedChild(t *testing.T) {
	r, s, parent, wf := workflowParent(t)
	ctx := context.Background()
	child, e := r.AdmitWorkflowHandoff(ctx, parent.ID, wf.ID, "ws", json.RawMessage(`{"private":true}`))
	must(t, e)
	if child == nil {
		t.Fatal("no child")
	}
	stopped, e := r.CancelHandoff(ctx, parent.ID)
	must(t, e)
	if stopped.WorkflowRunID == nil || *stopped.WorkflowRunID != child.ID {
		t.Fatal(stopped)
	}
	after, e := workflows.NewStore(s).GetRun(ctx, child.ID)
	must(t, e)
	if after.Status != workflows.RunCanceled {
		t.Fatal(after)
	}
}
func TestScheduledHandoffRaceNeverLeavesLiveChild(t *testing.T) {
	r, s, parent, wf := workflowParent(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(2)
	var stopped ScheduledTaskRun
	var stopErr error
	go func() {
		defer wg.Done()
		_, _ = r.AdmitWorkflowHandoff(ctx, parent.ID, wf.ID, "ws", json.RawMessage("null"))
	}()
	go func() { defer wg.Done(); stopped, stopErr = r.CancelHandoff(ctx, parent.ID) }()
	wg.Wait()
	must(t, stopErr)
	if stopped.Status != "canceled" {
		t.Fatal(stopped)
	}
	var n int
	must(t, s.Reader.QueryRow(`SELECT count(*) FROM workflow_runs WHERE status IN('pending','running')`).Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}
func TestScheduledHandoffBusyIsNoMutationAndCancellationRollback(t *testing.T) {
	r, s, parent, wf := workflowParent(t)
	ctx := context.Background()
	child, e := workflows.NewStore(s).CreateRun(ctx, wf.ID, "ws", json.RawMessage("null"), nil)
	must(t, e)
	v, e := r.AdmitWorkflowHandoff(ctx, parent.ID, wf.ID, "ws", json.RawMessage("null"))
	must(t, e)
	if v != nil {
		t.Fatal(v)
	}
	current, e := r.GetRun(ctx, parent.ID)
	must(t, e)
	if current.WorkflowRunID != nil {
		t.Fatal(current)
	}
	_, e = workflows.NewStore(s).RequestCancel(ctx, child.ID)
	must(t, e)
	v, e = r.AdmitWorkflowHandoff(ctx, parent.ID, wf.ID, "ws", json.RawMessage("null"))
	must(t, e)
	if v == nil {
		t.Fatal("no child")
	}
	_, e = s.Writer.Exec(`CREATE TRIGGER fail_child_cancel BEFORE UPDATE OF status ON workflow_runs BEGIN SELECT RAISE(ABORT,'private cancel failure'); END`)
	must(t, e)
	_, e = r.CancelHandoff(ctx, parent.ID)
	if e == nil {
		t.Fatal("accepted trigger")
	}
	current, e = r.GetRun(ctx, parent.ID)
	must(t, e)
	if current.Status != "running" {
		t.Fatal(current)
	}
}
