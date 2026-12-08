package runtime

import (
	"context"
	"testing"

	"otto/internal/swarmrepo"
)

func TestClearProjectStopsActualRunsBeforeRemovingBoardAndKeepsSpendHistory(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	run := w.run(t, "task")
	guard := w.h.runCancels.Register(run.ID)
	defer guard.Close()
	_, e := repo.CreateMessage(ctx, swarmrepo.NewMessage{SwarmID: w.task.SwarmID, WorkspaceID: w.task.WorkspaceID, ProjectID: &w.task.ProjectID, Kind: "note", Body: "private board"})
	if e != nil {
		t.Fatal(e)
	}
	result, e := w.h.ClearProject(ctx, w.task.ProjectID)
	if e != nil || result.RunsStopped != 1 || result.TasksDeleted != 1 || result.MessagesDeleted != 1 {
		t.Fatal(result, e)
	}
	if !guard.IsCancelled() {
		t.Fatal("board clear left actual run authority live")
	}
	current, e := repo.GetRun(ctx, run.ID)
	if e != nil || current.Status != "stopped" || current.FinishedAt == nil {
		t.Fatal(current, e)
	}
	if _, e = repo.GetProject(ctx, w.task.ProjectID); e != nil {
		t.Fatal("board clear removed project", e)
	}
	tasks, e := repo.ListTasks(ctx, w.task.ProjectID)
	if e != nil || len(tasks) != 0 {
		t.Fatal(tasks, e)
	}
}
func TestStopRunPreservesCompletedResultAndSignalsActualAuthority(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	repo := w.h.options.Repository
	run := w.run(t, "task")
	guard := w.h.runCancels.Register(run.ID)
	defer guard.Close()
	_, e := repo.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Status: valuePointer("done")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := w.h.StopRun(ctx, run.ID)
	if e != nil || row.Status != "done" || !guard.IsCancelled() {
		t.Fatal(row, e)
	}
	queued := w.run(t, "task")
	row, e = w.h.StopRun(ctx, queued.ID)
	if e != nil || row.Status != "stopped" || row.FinishedAt == nil {
		t.Fatal(row, e)
	}
}
func TestDeleteSwarmStopsRunAuthorityBeforeActualCascade(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	run := w.run(t, "task")
	guard := w.h.runCancels.Register(run.ID)
	defer guard.Close()
	if e := w.h.DeleteSwarm(ctx, w.task.SwarmID); e != nil {
		t.Fatal(e)
	}
	if !guard.IsCancelled() {
		t.Fatal("cascade left actual run authority live")
	}
	if _, e := w.h.options.Repository.GetSwarm(ctx, w.task.SwarmID); e == nil {
		t.Fatal("swarm survived delete")
	}
	if _, e := w.h.options.Repository.GetRun(ctx, run.ID); e == nil {
		t.Fatal("run survived cascade")
	}
}
