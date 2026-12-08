package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

func completionRun(t *testing.T, s *Store) WorkflowRun {
	t.Helper()
	wf, e := s.Create(context.Background(), "w", "completion", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.CreateRun(context.Background(), wf.ID, "w", json.RawMessage(`{}`), nil)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func assertCompletionOpen(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
		t.Fatal("unrelated or uncommitted change closed subscription")
	default:
	}
}
func assertCompletionClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("committed completion did not notify")
	}
}
func TestCompletionSubscriptionsTargetStoreRunAndReleaseEntries(t *testing.T) {
	s, db := workflowDB(t)
	other, _ := workflowDB(t)
	r := completionRun(t, s)
	r2 := completionRun(t, s)
	a, release := s.SubscribeRunCompletion(r.ID)
	defer release()
	b, rb := s.SubscribeRunCompletion(r2.ID)
	defer rb()
	c, rc := other.SubscribeRunCompletion(r.ID)
	defer rc()
	_, e := s.UpdateRun(context.Background(), r.ID, RunRunning, []NodeRunState{}, nil, false)
	if e != nil {
		t.Fatal(e)
	}
	assertCompletionOpen(t, a)
	_, e = s.UpdateRun(context.Background(), r.ID, RunSuccess, []NodeRunState{}, nil, true)
	if e != nil {
		t.Fatal(e)
	}
	assertCompletionClosed(t, a)
	assertCompletionOpen(t, b)
	assertCompletionOpen(t, c)
	release()
	release()
	rb()
	rc()
	completionHub.Lock()
	defer completionHub.Unlock()
	for key := range completionHub.receivers {
		if key.db == db || key.db == other.db {
			t.Fatal("empty completion entry retains store", key)
		}
	}
}
func TestCompletionSubscriptionPostcommitCancelAndRollback(t *testing.T) {
	s, db := workflowDB(t)
	r := completionRun(t, s)
	ch, release := s.SubscribeRunCompletion(r.ID)
	defer release()
	rollback := errors.New("rollback")
	e := db.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := CancelInTransaction(context.Background(), tx, r.ID)
		if e != nil {
			return e
		}
		assertCompletionOpen(t, ch)
		return rollback
	})
	if !errors.Is(e, rollback) {
		t.Fatal(e)
	}
	assertCompletionOpen(t, ch)
	e = db.WithWrite(context.Background(), func(tx *sql.Tx) error { _, e := CancelInTransaction(context.Background(), tx, r.ID); return e })
	if e != nil {
		t.Fatal(e)
	}
	assertCompletionOpen(t, ch)
	s.AnnounceCancel(r.ID)
	assertCompletionClosed(t, ch)
}
func TestCompletionForgedHintDoesNotChangeDurableAuthority(t *testing.T) {
	s, _ := workflowDB(t)
	r := completionRun(t, s)
	ch, release := s.SubscribeRunCompletion(r.ID)
	defer release()
	announceCompletion(s.db, r.ID)
	assertCompletionClosed(t, ch)
	got, e := s.GetRun(context.Background(), r.ID)
	if e != nil || got.Status != RunPending {
		t.Fatal(got, e)
	}
}
func TestCompletionConcurrentNotifyReleaseHasNoRetainedEntries(t *testing.T) {
	s, db := workflowDB(t)
	r := completionRun(t, s)
	for range 100 {
		_, release := s.SubscribeRunCompletion(r.ID)
		var wg sync.WaitGroup
		wg.Add(3)
		go func() { defer wg.Done(); release() }()
		go func() { defer wg.Done(); announceCompletion(db, r.ID) }()
		go func() { defer wg.Done(); release() }()
		wg.Wait()
	}
	completionHub.Lock()
	defer completionHub.Unlock()
	for key := range completionHub.receivers {
		if key.db == db {
			t.Fatal("completion entry retained store after notify/release")
		}
	}
}

func TestCompletionFailedTerminalWriteDoesNotNotify(t *testing.T) {
	s, db := workflowDB(t)
	r := completionRun(t, s)
	ch, release := s.SubscribeRunCompletion(r.ID)
	defer release()
	_, e := db.Writer.Exec(`CREATE TRIGGER completion_write_failure BEFORE UPDATE OF status ON workflow_runs BEGIN SELECT RAISE(ABORT,'private completion failure'); END`)
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.UpdateRun(context.Background(), r.ID, RunSuccess, []NodeRunState{}, nil, true)
	if e == nil {
		t.Fatal("terminal fixture write should fail")
	}
	assertCompletionOpen(t, ch)
	_, e = db.Writer.Exec(`DROP TRIGGER completion_write_failure`)
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.UpdateRun(context.Background(), r.ID, RunSuccess, []NodeRunState{}, nil, true)
	if e != nil {
		t.Fatal(e)
	}
	assertCompletionClosed(t, ch)
}
func TestCompletionNilStoreCapabilityIsPassive(t *testing.T) {
	var s *Store
	ch, release := s.SubscribeRunCompletion("missing")
	if ch != nil {
		t.Fatal("nil store created active subscription")
	}
	release()
	release()
}
