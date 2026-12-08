package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

func TestStartAdmittedRunsOnlyCommittedSelectedChildWithoutReinsertion(t *testing.T) {
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Admitted", "", "", Graph{Nodes: []Node{{ID: "log", Kind: "log"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	var child, untouched WorkflowRun
	e = store.db.WithWrite(ctx, func(tx *sql.Tx) error {
		var e error
		child, e = InsertRun(ctx, tx, wf.ID, "w", json.RawMessage(`{"selected":true}`), ptrString("u"))
		if e != nil {
			return e
		}
		untouched, e = InsertRun(ctx, tx, wf.ID, "w", json.RawMessage(`{"other":true}`), nil)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	accepted, e := s.StartAdmitted(ctx, child.ID)
	if e != nil || accepted.ID != child.ID {
		t.Fatal(accepted, e)
	}
	got := awaitWorkflow(t, store, child.ID)
	if got.Status != RunSuccess || string(got.Input) != `{"selected":true}` || got.CreatedBy == nil || *got.CreatedBy != "u" {
		t.Fatal(got)
	}
	other, e := store.GetRun(ctx, untouched.ID)
	if e != nil || other.Status != RunPending {
		t.Fatal("unselected durable row admitted", other, e)
	}
	var count int
	if e = store.db.Reader.QueryRowContext(ctx, "SELECT count(*) FROM workflow_runs WHERE workflow_id=?", wf.ID).Scan(&count); e != nil || count != 2 {
		t.Fatal("run duplicated", count, e)
	}
}
func TestStartAdmittedConcurrentOwnedRowIsIdempotentAndKeepsPersistedScope(t *testing.T) {
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Owned", "", "", Graph{Nodes: []Node{{ID: "prefix", Kind: "log"}, {ID: "gate", Kind: "human_approval"}}, Edges: []Edge{{ID: "a", Source: "prefix", Target: "gate"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	child, e := store.CreateRun(ctx, wf.ID, "w", json.RawMessage(`{}`), nil)
	if e != nil {
		t.Fatal(e)
	}
	scope := `{"start_node":"gate","only_node":true}`
	if _, e = store.db.Writer.ExecContext(ctx, "UPDATE workflow_runs SET resume_scope_json=? WHERE id=?", scope, child.ID); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for range 12 {
		wg.Go(func() { _, e := s.StartAdmitted(ctx, child.ID); errs <- e })
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	eventually(t, func() bool { r, e := store.GetRun(ctx, child.ID); return e == nil && r.WaitingApproval })
	var persisted string
	if e = store.db.Reader.QueryRowContext(ctx, "SELECT resume_scope_json FROM workflow_runs WHERE id=?", child.ID).Scan(&persisted); e != nil || persisted != scope {
		t.Fatal("persisted scope replaced", persisted, e)
	}
	if c := s.RuntimeCounts(); c.Parked != 1 || c.Drivers != 1 || c.Queued != 0 {
		t.Fatal("duplicate drivers", c)
	}
}
func TestStartAdmittedRejectsUncommittedMissingCanceledInterruptedAndClosed(t *testing.T) {
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Refuse", "", "", Graph{Nodes: []Node{{ID: "log", Kind: "log"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	rollback := errors.New("private rollback")
	e = store.db.WithWrite(ctx, func(tx *sql.Tx) error {
		uncommitted, e := InsertRun(ctx, tx, wf.ID, "w", nil, nil)
		if e != nil {
			return e
		}
		if _, e = s.StartAdmitted(ctx, uncommitted.ID); e == nil {
			t.Error("uncommitted run admitted")
		}
		return rollback
	})
	if !errors.Is(e, rollback) {
		t.Fatal(e)
	}
	canceled, e := store.CreateRun(ctx, wf.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.RequestCancel(ctx, canceled.ID); e != nil {
		t.Fatal(e)
	}
	interrupted, e := store.CreateRun(ctx, wf.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.UpdateRun(ctx, interrupted.ID, RunPending, []NodeRunState{{NodeID: "log", Status: NodeRunning}}, nil, false); e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"missing", canceled.ID, interrupted.ID} {
		if _, e = s.StartAdmitted(ctx, id); e == nil {
			t.Fatal("unsafe selected row admitted", id)
		}
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = s.StartAdmitted(canceledCtx, "missing"); e == nil {
		t.Fatal("canceled admission accepted")
	}
	s.Close()
	if _, e = s.StartAdmitted(ctx, "missing"); e == nil {
		t.Fatal("closed admission accepted")
	}
}
