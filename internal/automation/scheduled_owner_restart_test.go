package automation

import (
	"context"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/workflows"
	"testing"
)

// This exercises the actual persisted handoff/recovery waiter. No workflow is
// dispatched, no process is spawned and no fake workflow runtime is installed.
func sourceRestartHandoff(t *testing.T) (*ScheduledService, ScheduledOptions, ScheduledTask, ScheduledTaskRun, workflows.WorkflowRun) {
	t.Helper()
	s, o := scheduledServiceFixture(t)
	ctx := context.Background()
	input := DefaultScheduledTask("ws", "private restart handoff")
	input.Kind = "workflow"
	input.CreatedBy = pointer("owner")
	input.Schedule = json.RawMessage(`{"cadence":"once","run_at":"2020-01-01T00:00:00Z"}`)
	task, err := o.Tasks.Create(ctx, input)
	must(t, err)
	parent, err := o.Tasks.AdmitRun(ctx, task, "schedule")
	must(t, err)
	repo := workflows.NewStore(o.Tasks.store)
	wf, err := repo.Create(ctx, "ws", "original persisted workflow", "", "", workflows.Graph{}, "owner")
	must(t, err)
	child, err := o.Tasks.AdmitWorkflowHandoff(ctx, parent.ID, wf.ID, "ws", json.RawMessage(`{"source":"private restart regression"}`))
	must(t, err)
	if child == nil {
		t.Fatal("original workflow was not admitted")
	}
	reaped, attached, err := s.ReapInterrupted(ctx)
	must(t, err)
	if reaped != 0 || attached != 1 {
		t.Fatal("initial real handoff did not reattach", reaped, attached)
	}
	return s, o, task, parent, *child
}

func TestScheduledOwnerShutdownPreservesWorkflowForRestart(t *testing.T) {
	t.Run("explicit service Close", func(t *testing.T) {
		assertScheduledOwnerRestart(t, func(s *ScheduledService) { s.Close() })
	})
	t.Run("composition parent cancellation before Close", func(t *testing.T) {
		assertScheduledOwnerRestart(t, func(s *ScheduledService) {
			// automationRuntime.Close cancels its parent context before calling
			// scheduled.Close. Exercise that same real service-context boundary.
			s.cancel()
			s.workers.Wait()
			s.Close()
		})
	})
}

func assertScheduledOwnerRestart(t *testing.T, shutdown func(*ScheduledService)) {
	t.Helper()
	s, o, task, parent, child := sourceRestartHandoff(t)
	ctx := context.Background()
	shutdown(s) // Daemon ownership ends; this is not the user's CancelRun action.
	old, err := o.Tasks.GetRun(ctx, parent.ID)
	must(t, err)
	if old.Status != "running" || old.FinishedAt != nil {
		t.Errorf("daemon shutdown consumed recoverable parent: %+v", old)
	}
	repo := workflows.NewStore(o.Tasks.store)
	original, err := repo.GetRun(ctx, child.ID)
	must(t, err)
	if original.Status != workflows.RunPending {
		t.Errorf("daemon shutdown canceled existing child: %+v", original)
	}
	after, err := o.Tasks.Get(ctx, task.ID)
	must(t, err)
	if after.LastRunAt != nil || !scheduledDue(after, chronotime.Now()) {
		t.Errorf("daemon shutdown spent once occurrence: %+v", after)
	}

	next, err := NewScheduledService(ctx, o)
	must(t, err)
	t.Cleanup(next.Close)
	reaped, attached, err := next.ReapInterrupted(ctx)
	must(t, err)
	if reaped != 0 || attached != 1 {
		t.Fatalf("restart lost original waiter: reaped=%d attached=%d", reaped, attached)
	}
	_, err = repo.UpdateRun(ctx, child.ID, workflows.RunSuccess, []workflows.NodeRunState{}, nil, true)
	must(t, err)
	finished := waitRun(t, o.Tasks, parent.ID, "ok")
	next.workers.Wait()
	if finished.WorkflowRunID == nil || *finished.WorkflowRunID != child.ID || finished.ReportPath == nil {
		t.Fatal("restart did not settle actual original child", finished)
	}
	var childCount, parentCount int
	must(t, o.Tasks.store.Reader.QueryRow(`SELECT COUNT(*) FROM workflow_runs`).Scan(&childCount))
	must(t, o.Tasks.store.Reader.QueryRow(`SELECT COUNT(*) FROM scheduled_task_runs`).Scan(&parentCount))
	if childCount != 1 || parentCount != 1 {
		t.Fatal("restart replayed handoff", childCount, parentCount)
	}
	after, err = o.Tasks.Get(ctx, task.ID)
	must(t, err)
	if after.LastRunAt == nil || scheduledDue(after, chronotime.Now()) {
		t.Fatal("real recovered completion did not settle once", after)
	}
}

func TestScheduledExplicitUserStopStillCancelsAndSettlesWorkflow(t *testing.T) {
	s, o, task, parent, child := sourceRestartHandoff(t)
	if !s.CancelRun(parent.ID) {
		t.Fatal("actual recovered run was not stoppable")
	}
	s.workers.Wait()
	ctx := context.Background()
	stopped, err := o.Tasks.GetRun(ctx, parent.ID)
	must(t, err)
	if stopped.Status != "canceled" || stopped.FinishedAt == nil {
		t.Fatal("explicit user Stop was not persisted", stopped)
	}
	original, err := workflows.NewStore(o.Tasks.store).GetRun(ctx, child.ID)
	must(t, err)
	if original.Status != workflows.RunCanceled {
		t.Fatal("explicit Stop did not cancel original child", original)
	}
	after, err := o.Tasks.Get(ctx, task.ID)
	must(t, err)
	if after.LastRunAt == nil || scheduledDue(after, chronotime.Now()) {
		t.Fatal("explicit Stop did not settle once occurrence", after)
	}
}
