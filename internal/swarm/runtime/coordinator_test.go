package runtime

import (
	"context"
	"encoding/json"
	"otto/internal/swarmrepo"
	"testing"
	"time"
)

func TestActualCoordinatorCapacityWaitingAndVerificationReasonKeepSourceSince(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	if _, e := repo.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("todo")}); e != nil {
		t.Fatal(e)
	}
	config := json.RawMessage(`{"max_parallel_sessions":1}`)
	if _, e := repo.UpdateSwarm(ctx, w.task.SwarmID, swarmrepo.SwarmPatch{Config: &config}); e != nil {
		t.Fatal(e)
	}
	run := w.run(t, "task")
	if e := w.h.Tick(ctx, w.task.SwarmID); e != nil {
		t.Fatal(e)
	}
	waiting := w.h.WaitingFor(w.task.SwarmID)
	first, ok := waiting[w.task.ID]
	if !ok || first.Code != "capacity" || first.Detail != "All 1/1 parallel slots are busy" {
		t.Fatal(waiting)
	}
	if e := w.h.Tick(ctx, w.task.SwarmID); e != nil {
		t.Fatal(e)
	}
	if current := w.h.WaitingFor(w.task.SwarmID)[w.task.ID]; !current.Since.Equal(first.Since) {
		t.Fatal("unchanged reason reset source since", first, current)
	}
	if _, e := repo.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Status: valuePointer("error")}); e != nil {
		t.Fatal(e)
	}
	guard, ok := w.h.options.Control.AdmitVerification(w.task.ID, w.dev.ID, w.task.SwarmID)
	if !ok {
		t.Fatal("guard")
	}
	defer guard.Close()
	time.Sleep(time.Millisecond)
	if e := w.h.Tick(ctx, w.task.SwarmID); e != nil {
		t.Fatal(e)
	}
	current := w.h.WaitingFor(w.task.SwarmID)[w.task.ID]
	if current.Code != "verifying" || !current.Since.After(first.Since) {
		t.Fatal(current, first)
	}
	// Returned maps own their values; consumers cannot alter scheduler state.
	waiting = w.h.WaitingFor(w.task.SwarmID)
	delete(waiting, w.task.ID)
	if len(w.h.WaitingFor(w.task.SwarmID)) != 1 {
		t.Fatal("waiting alias")
	}
}
func TestActualCoordinatorReservationFailureRollsClaimBackWithoutAttemptOrSpawn(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	if _, e := repo.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("todo")}); e != nil {
		t.Fatal(e)
	}
	if _, e := w.h.options.Store.Writer.Exec(`CREATE TRIGGER reject_private_run BEFORE INSERT ON swarm_runs BEGIN SELECT RAISE(FAIL,'private reservation failure'); END`); e != nil {
		t.Fatal(e)
	}
	if e := w.h.Tick(ctx, w.task.SwarmID); e != nil {
		t.Fatal(e)
	}
	row := w.current(t)
	if row.Status != "todo" || row.Attempts != 0 {
		t.Fatal(row)
	}
	runs, e := repo.ListRuns(ctx, swarmrepo.RunFilter{SwarmID: &row.SwarmID})
	if e != nil || len(runs) != 0 {
		t.Fatal(runs, e)
	}
	sessions, e := w.h.options.Manager.ListByWorkspace(ctx, row.WorkspaceID)
	if e != nil || len(sessions) != 0 {
		t.Fatal("failed reservation reached provider", sessions, e)
	}
}
func TestActualCoordinatorRunCountCapLetsAdmittedWorkSettleBeforePause(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	if _, e := repo.UpdateSwarm(ctx, w.task.SwarmID, swarmrepo.SwarmPatch{MaxTotalRuns: nullablePointer(valuePointer(int64(1)))}); e != nil {
		t.Fatal(e)
	}
	run := w.run(t, "task")
	if e := w.h.Tick(ctx, w.task.SwarmID); e != nil {
		t.Fatal(e)
	}
	row, e := repo.GetSwarm(ctx, w.task.SwarmID)
	if e != nil || row.Status != "active" {
		t.Fatal("active turn prematurely budget-paused", row, e)
	}
	if _, e = repo.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Status: valuePointer("error")}); e != nil {
		t.Fatal(e)
	}
	if e = w.h.Tick(ctx, row.ID); e != nil {
		t.Fatal(e)
	}
	row, e = repo.GetSwarm(ctx, row.ID)
	if e != nil || row.Status != "paused" || row.PauseReason == nil || *row.PauseReason != "run budget reached (1/1 runs)" {
		t.Fatal(row, e)
	}
}
func TestActualCoordinatorRestartStopAndCloseOwnBellAndGenerations(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	if _, e := w.h.options.Repository.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("blocked")}); e != nil {
		t.Fatal(e)
	}
	if !w.h.StartCoordinator(w.task.SwarmID) || !w.h.StartCoordinator(w.task.SwarmID) {
		t.Fatal("restart admission")
	}
	w.h.StopCoordinator(w.task.SwarmID)
	deadline := time.Now().Add(2 * time.Second)
	for w.h.CoordinatorCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("stopped coordinator retained")
		}
		time.Sleep(time.Millisecond)
	}
	if e := w.h.CloseContext(ctx); e != nil {
		t.Fatal(e)
	}
	if w.h.StartCoordinator(w.task.SwarmID) {
		t.Fatal("closed host admitted coordinator")
	}
}
