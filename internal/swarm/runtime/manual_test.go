package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/swarmrepo"
)

func TestManualTaskSourceStateAndBudgetGatesCannotAdvanceAttempts(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	for _, state := range []string{"in_progress", "verifying", "done", "in_review"} {
		if _, e := repo.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer(state)}); e != nil {
			t.Fatal(e)
		}
		if _, e := w.h.RunTask(ctx, w.task.ID); e == nil || e.Error() != "conflict: task is "+state+" — only a todo, blocked or backlog task can be run" {
			t.Fatal(state, e)
		}
	}
	if _, e := repo.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("todo")}); e != nil {
		t.Fatal(e)
	}
	if e := repo.SetSwarmStatus(ctx, w.task.SwarmID, "aborted"); e != nil {
		t.Fatal(e)
	}
	if _, e := w.h.RunTask(ctx, w.task.ID); e == nil || e.Error() != "conflict: swarm is aborted — tasks can't run" {
		t.Fatal(e)
	}
	if e := repo.PauseSwarmWithReason(ctx, w.task.SwarmID, " "); e != nil {
		t.Fatal(e)
	}
	if _, e := w.h.RunTask(ctx, w.task.ID); e == nil || !strings.Contains(e.Error(), "raise the budget and resume first") {
		t.Fatal("whitespace pause reason bypassed", e)
	}
	if _, e := repo.UpdateSwarm(ctx, w.task.SwarmID, swarmrepo.SwarmPatch{MaxTotalRuns: nullablePointer(valuePointer(int64(0)))}); e != nil {
		t.Fatal(e)
	}
	if e := repo.SetSwarmStatus(ctx, w.task.SwarmID, "active"); e != nil {
		t.Fatal(e)
	}
	if _, e := w.h.RunTask(ctx, w.task.ID); e == nil || !strings.Contains(e.Error(), "swarm budget exhausted: run budget reached (0/0 runs)") {
		t.Fatal(e)
	}
	task := w.current(t)
	if task.Attempts != 0 {
		t.Fatal("refused manual attempt counted", task)
	}
	rows, e := repo.ListRuns(ctx, swarmrepo.RunFilter{SwarmID: &w.task.SwarmID})
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
func TestManualTaskBusyAndVerifierReservationsDoNotSpendSlotOrAttempt(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	if _, e := repo.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("blocked")}); e != nil {
		t.Fatal(e)
	}
	held, ok := w.h.options.Control.AdmitVerification(w.task.ID, w.dev.ID, w.task.SwarmID)
	if !ok {
		t.Fatal("verification fixture admission")
	}
	if _, e := w.h.RunTask(ctx, w.task.ID); e == nil || !strings.Contains(e.Error(), "is busy with another turn") {
		t.Fatal(e)
	}
	held.Close()
	existing := w.run(t, "scheduled")
	if _, e := w.h.RunTask(ctx, w.task.ID); e == nil || !strings.Contains(e.Error(), "is busy with another turn") {
		t.Fatal(e)
	}
	task := w.current(t)
	if task.Attempts != 0 {
		t.Fatal(task)
	}
	rows, e := repo.ListRuns(ctx, swarmrepo.RunFilter{SwarmID: &w.task.SwarmID})
	if e != nil || len(rows) != 1 || rows[0].ID != existing.ID {
		t.Fatal(rows, e)
	}
}

func TestManualReservationAtCapacityDoesNotAdvanceTaskAttempts(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	if _, e := repo.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("todo")}); e != nil {
		t.Fatal(e)
	}
	if _, e := repo.UpdateSwarm(ctx, w.task.SwarmID, swarmrepo.SwarmPatch{Config: valuePointer(json.RawMessage(`{"max_parallel_sessions":1}`))}); e != nil {
		t.Fatal(e)
	}
	existing, e := repo.CreateRun(ctx, swarmrepo.NewRun{SwarmID: w.task.SwarmID, WorkspaceID: w.task.WorkspaceID, AgentID: w.manager.ID, Kind: "scheduled", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = w.h.RunTask(ctx, w.task.ID); e == nil || !strings.Contains(e.Error(), "run capacity exhausted") {
		t.Fatal(e)
	}
	task := w.current(t)
	if task.Attempts != 0 || task.Status != "todo" {
		t.Fatal("failed reservation changed task", task)
	}
	rows, e := repo.ListRuns(ctx, swarmrepo.RunFilter{SwarmID: &w.task.SwarmID})
	if e != nil || len(rows) != 1 || rows[0].ID != existing.ID {
		t.Fatal(rows, e)
	}
}
