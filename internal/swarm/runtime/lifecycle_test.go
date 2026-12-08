package runtime

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
	"time"
)

func TestSourceChannelActivationCannotRestartAbortedOrBudgetPausedSwarm(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	if e := repo.SetSwarmStatus(ctx, w.task.SwarmID, "aborted"); e != nil {
		t.Fatal(e)
	}
	if _, e := w.h.Activate(ctx, w.task.WorkspaceID, w.task.SwarmID, ActivateChannel); e == nil {
		t.Fatal("aborted channel restarted")
	} else {
		var problem core.Error
		if !errors.As(e, &problem) || problem.Kind != core.Conflict || problem.Detail != "it was aborted — start it from Otto" {
			t.Fatal(e)
		}
	}
	if e := repo.PauseSwarmWithReason(ctx, w.task.SwarmID, "max_total_runs reached"); e != nil {
		t.Fatal(e)
	}
	if _, e := w.h.Activate(ctx, w.task.WorkspaceID, w.task.SwarmID, ActivateChannel); e == nil || !strings.Contains(e.Error(), "it is paused (max_total_runs reached)") {
		t.Fatal(e)
	}
	if w.h.CoordinatorCount() != 0 {
		t.Fatal("refused activation started coordinator")
	}
}
func TestSourceLifecycleActivationWaitsOperationBoundaryAndPreservesClock(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	if _, e := repo.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("blocked")}); e != nil {
		t.Fatal(e)
	}
	unlock, e := w.h.options.Control.Operation(ctx, w.task.SwarmID)
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { _, e := w.h.Activate(ctx, w.task.WorkspaceID, w.task.SwarmID, ActivateUserStart); done <- e }()
	select {
	case e := <-done:
		unlock()
		t.Fatal("activation crossed lifecycle guard", e)
	case <-time.After(20 * time.Millisecond):
	}
	if e = repo.SetSwarmStatus(ctx, w.task.SwarmID, "aborted"); e != nil {
		unlock()
		t.Fatal(e)
	}
	unlock()
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	row, e := repo.GetSwarm(ctx, w.task.SwarmID)
	if e != nil || row.Status != "active" || row.RunStartedAt == nil {
		t.Fatal(row, e)
	}
	started := *row.RunStartedAt
	if _, e = w.h.Activate(ctx, row.WorkspaceID, row.ID, ActivateResume); e != nil {
		t.Fatal(e)
	}
	row, e = repo.GetSwarm(ctx, row.ID)
	if e != nil || row.RunStartedAt == nil || !row.RunStartedAt.Equal(started) {
		t.Fatal("already-active activation reset budget clock", row, e)
	}
}
func TestSourcePauseAndAbortStopActualRowsAndCancellationAuthorities(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	run := w.run(t, "task")
	registration := w.h.runCancels.Register(run.ID)
	defer registration.Close()
	verify, ok := w.h.options.Control.AdmitVerification(w.task.ID, w.dev.ID, w.task.SwarmID)
	if !ok {
		t.Fatal("verify admission")
	}
	defer verify.Close()
	row, e := w.h.Pause(ctx, w.task.WorkspaceID, w.task.SwarmID)
	if e != nil || row.Status != "paused" || row.RunStartedAt != nil || !registration.IsCancelled() || !verify.Cancel.Cancelled() {
		t.Fatal(row, e)
	}
	current, e := repo.GetRun(ctx, run.ID)
	if e != nil || current.Status != "stopped" || current.Error == nil || *current.Error != "paused" {
		t.Fatal(current, e)
	}
	next := w.run(t, "task")
	nextRegistration := w.h.runCancels.Register(next.ID)
	defer nextRegistration.Close()
	row, e = w.h.Abort(ctx, w.task.WorkspaceID, w.task.SwarmID)
	if e != nil || row.Status != "aborted" || !nextRegistration.IsCancelled() || w.h.CoordinatorCount() != 0 {
		t.Fatal(row, e)
	}
	current, e = repo.GetRun(ctx, next.ID)
	if e != nil || current.Status != "stopped" {
		t.Fatal(current, e)
	}
	if _, e = repo.GetTask(ctx, w.task.ID); e != nil {
		t.Fatal("abort deleted source board", e)
	}
}
