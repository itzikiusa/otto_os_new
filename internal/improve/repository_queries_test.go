package improve

import (
	"context"
	"errors"
	"otto/internal/core"
	"reflect"
	"testing"
)

func TestImprovementQueriesAndBootRecoveryUseActualRows(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	id := core.NewID()
	if _, x := f.s.Writer.Exec(`INSERT INTO improvement_runs(id,workspace_id,trigger,status,error,started_at) VALUES(?,?,'scheduled','running','keep original',?)`, id, f.ws, timestamp()); x != nil {
		t.Fatal(x)
	}
	if running, x := e.HasRunning(ctx, f.ws); x != nil || !running {
		t.Fatal(running, x)
	}
	rs, x := e.ListRuns(ctx, f.ws, -1)
	if x != nil || len(rs) != 1 || rs[0].ID != id || rs[0].Trigger != TriggerScheduled {
		t.Fatalf("%+v %v", rs, x)
	}
	if rs, x := e.ListRuns(ctx, f.ws, 0); x != nil || len(rs) != 0 || rs == nil {
		t.Fatalf("%+v %v", rs, x)
	}
	if n, x := e.FailOrphanedRuns(ctx); x != nil || n != 1 {
		t.Fatal(n, x)
	}
	run, x := e.GetRun(ctx, id)
	if x != nil || run.Status != RunFailed || run.Error == nil || *run.Error != "keep original" || run.FinishedAt == nil {
		t.Fatalf("%+v %v", run, x)
	}
	if n, x := e.FailOrphanedRuns(ctx); x != nil || n != 0 {
		t.Fatal(n, x)
	}
	if busy, x := e.HasRunning(ctx, f.ws); x != nil || busy {
		t.Fatal(busy, x)
	}
	before := "previous"
	editID := manualEdit(t, f, f.root+"/MEMORY.md", Modify, &before, "next", "pending")
	edit, x := e.GetEdit(ctx, editID)
	if x != nil {
		t.Fatal(x)
	}
	byRun, x := e.ListEditsByRun(ctx, edit.RunID)
	if x != nil || len(byRun) != 1 || byRun[0].ID != editID {
		t.Fatal(byRun, x)
	}
	pending, x := e.ListEditsByStatus(ctx, f.ws, EditPending)
	if x != nil || len(pending) != 1 || !reflect.DeepEqual(pending[0], edit) {
		t.Fatal(pending, x)
	}
	if applied, x := e.ListEditsByStatus(ctx, f.ws, EditApplied); x != nil || len(applied) != 0 || applied == nil {
		t.Fatal(applied, x)
	}
	if x := e.Close(ctx); x != nil {
		t.Fatal(x)
	}
	if _, x := e.ListRuns(ctx, f.ws, 50); x == nil {
		t.Fatal("query admitted after Close")
	}
}
func TestOrphanRecoveryPreservesCompletedAndSetsSourceDiagnostic(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	doneID := core.NewID()
	if _, x := f.s.Writer.Exec(`INSERT INTO improvement_runs(id,workspace_id,trigger,status,summary,started_at) VALUES(?,?,'manual','done','ok',?)`, doneID, f.ws, timestamp()); x != nil {
		t.Fatal(x)
	}
	id := core.NewID()
	_, x := f.s.Writer.Exec(`INSERT INTO improvement_runs(id,workspace_id,trigger,status,started_at) VALUES(?,?,'manual','running',?)`, id, f.ws, timestamp())
	if x != nil {
		t.Fatal(x)
	}
	if n, x := e.FailOrphanedRuns(ctx); x != nil || n != 1 {
		t.Fatal(n, x)
	}
	r, x := e.GetRun(ctx, id)
	if x != nil || r.Error == nil || *r.Error != "interrupted: the daemon restarted while this run was in progress" {
		t.Fatal(r, x)
	}
	completed, x := e.GetRun(ctx, doneID)
	if x != nil || completed.Status != RunDone || completed.Summary != "ok" {
		t.Fatal(completed, x)
	}
	if n, x := e.FailOrphanedRuns(ctx); x != nil || n != 0 {
		t.Fatal(n, x)
	}
}
func TestSourceImprovementAdmissionSerializesAllWorkspaceTriggers(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	type result struct {
		r run
		e error
	}
	ch := make(chan result, 2)
	for _, trigger := range []Trigger{TriggerManual, TriggerLive} {
		go func(trigger Trigger) { r, x := e.repo.createRunForTrigger(ctx, f.ws, trigger); ch <- result{r, x} }(trigger)
	}
	a, b := <-ch, <-ch
	wins := 0
	var winner run
	for _, v := range []result{a, b} {
		if v.e == nil {
			wins++
			winner = v.r
		} else {
			var typed core.Error
			if !errors.As(v.e, &typed) || typed.Kind != core.Conflict {
				t.Fatal(v.e)
			}
		}
	}
	if wins != 1 {
		t.Fatal(wins)
	}
	if x := e.repo.finishRun(ctx, winner.ID, "done", "finished", 0, 0, 0, nil); x != nil {
		t.Fatal(x)
	}
	live, x := e.repo.createRun(ctx, f.ws)
	if x != nil || live.Trigger != "live" {
		t.Fatal(live, x)
	}
	if x := e.repo.finishRun(ctx, live.ID, "done", "finished", 0, 0, 0, nil); x != nil {
		t.Fatal(x)
	}
	later, x := e.repo.createRunForTrigger(ctx, f.ws, TriggerScheduled)
	if x != nil || later.Trigger != "scheduled" {
		t.Fatal(later, x)
	}
}
