package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
)

func TestHostTransactionRollbackAndPostCommitCancelAnnouncement(t *testing.T) {
	s, db := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "Transaction", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	notices, unsubscribe := subscribeCancels(db)
	defer unsubscribe()
	other, otherDB := workflowDB(t)
	_ = other
	otherNotices, unother := subscribeCancels(otherDB)
	defer unother()
	rollback := errors.New("fixture rollback")
	var rolled WorkflowRun
	e = db.WithWrite(ctx, func(tx *sql.Tx) error {
		var e error
		rolled, e = InsertRun(ctx, tx, wf.ID, "w", json.RawMessage(`{"x":1}`), strPtr("u"))
		if e != nil {
			return e
		}
		return rollback
	})
	if !errors.Is(e, rollback) {
		t.Fatal(e)
	}
	if _, e = s.GetRun(ctx, rolled.ID); e == nil {
		t.Fatal("rolledback run visible")
	}
	var run WorkflowRun
	e = db.WithWrite(ctx, func(tx *sql.Tx) error {
		var e error
		run, e = InsertRun(ctx, tx, wf.ID, "w", json.RawMessage(`{}`), nil)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	e = db.WithWrite(ctx, func(tx *sql.Tx) error {
		rev, e := CancelInTransaction(ctx, tx, run.ID)
		if e != nil || rev == nil {
			t.Fatalf("cancel: %v %v", rev, e)
		}
		select {
		case <-notices:
			t.Fatal("announcement inside transaction")
		default:
		}
		return rollback
	})
	if !errors.Is(e, rollback) {
		t.Fatal(e)
	}
	row, e := s.GetRun(ctx, run.ID)
	if e != nil || row.Status != RunPending {
		t.Fatal(row, e)
	}
	var rev *int64
	e = db.WithWrite(ctx, func(tx *sql.Tx) error { var e error; rev, e = CancelInTransaction(ctx, tx, run.ID); return e })
	if e != nil || rev == nil {
		t.Fatal(rev, e)
	}
	select {
	case <-notices:
		t.Fatal("transaction helper announced before explicit postcommit")
	default:
	}
	s.AnnounceCancel(run.ID)
	select {
	case n := <-notices:
		if n.id != run.ID {
			t.Fatal(n)
		}
	default:
		t.Fatal("no postcommit announcement")
	}
	select {
	case <-otherNotices:
		t.Fatal("announcement leaked to another selected database")
	default:
	}
	e = db.WithWrite(ctx, func(tx *sql.Tx) error { rev, e = CancelInTransaction(ctx, tx, run.ID); return e })
	if e != nil || rev != nil {
		t.Fatal("terminal cancellation won twice", rev, e)
	}
}
