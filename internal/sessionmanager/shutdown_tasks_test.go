package sessionmanager

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"otto/internal/activityrepo"
)

func TestPermanentShutdownJoinsAcceptedTrailBeforeReturningAndRejectsLateAdmission(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	activity := activityrepo.New(repo.Pool())
	m.options.Activity = activity
	s := shell(t, m, ws, "while IFS= read -r line; do :; done")
	locked, release, writerDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	defer unlock()
	go func() {
		writerDone <- repo.Pool().WithWrite(context.Background(), func(*sql.Tx) error { close(locked); <-release; return nil })
	}()
	<-locked
	m.RecordUserMessage(context.Background(), s.ID, "accepted-before-shutdown")
	stopped := make(chan error, 1)
	go func() { _, _, e := m.ShutdownForRestart(context.Background()); stopped <- e }()
	premature := false
	select {
	case e := <-stopped:
		if e != nil {
			t.Error(e)
		}
		premature = true
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	if e := <-writerDone; e != nil {
		t.Fatal(e)
	}
	if !premature {
		select {
		case e := <-stopped:
			if e != nil {
				t.Fatal(e)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("shutdown did not finish after accepted trail drained")
		}
	}
	eventually(t, "accepted trail lost while shutting down", func() bool {
		rows, e := activity.ListTrail(context.Background(), s.ID, -1)
		return e == nil && len(rows) == 1 && rows[0].Summary == "accepted-before-shutdown"
	})
	if premature {
		t.Fatal("permanent shutdown returned while an accepted trail task was still blocked on the owned writer")
	}
	// A permanently stopped manager cannot schedule work that outlives its store.
	m.RecordUserMessage(context.Background(), s.ID, "after-permanent-shutdown")
	m.RecordApprovalTrail(s.ID, "fixture")
	rows, e := activity.ListTrail(context.Background(), s.ID, -1)
	if e != nil || len(rows) != 1 {
		t.Fatalf("late admission changed the drained trail: %#v, %v", rows, e)
	}
	if e := repo.Pool().Close(); e != nil {
		t.Fatal(e)
	}
	// This is synchronous/no-op after admission is closed, including approvals.
	m.RecordAgentMessage(context.Background(), s.ID, "late-agent", "late")
	m.RecordApprovalTrail(s.ID, "fixture")
}

func TestCancelledShutdownStillJoinsAlreadyAcceptedTrailWork(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	activity := activityrepo.New(repo.Pool())
	m.options.Activity = activity
	s := shell(t, m, ws, "while IFS= read -r line; do :; done")
	// Retire the process first so this test isolates owned trail work, not the
	// caller context's independent process-shutdown budget.
	if e := m.KillSession(context.Background(), s.ID); e != nil {
		t.Fatal(e)
	}
	locked, release, writerDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	defer unlock()
	go func() {
		writerDone <- repo.Pool().WithWrite(context.Background(), func(*sql.Tx) error { close(locked); <-release; return nil })
	}()
	<-locked
	m.RecordUserMessage(context.Background(), s.ID, "accepted-before-cancel")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stopped := make(chan error, 1)
	go func() { _, _, e := m.ShutdownForRestart(ctx); stopped <- e }()
	premature := false
	select {
	case <-stopped:
		premature = true
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	if e := <-writerDone; e != nil {
		t.Fatal(e)
	}
	if !premature {
		select {
		case e := <-stopped:
			if e != nil && !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("cancelled shutdown failed to join accepted work")
		}
	}
	eventually(t, "cancellation discarded accepted trail", func() bool {
		rows, e := activity.ListTrail(context.Background(), s.ID, -1)
		return e == nil && len(rows) == 1
	})
	if premature {
		t.Fatal("caller cancellation returned before accepted trail task finished")
	}
}

func TestCancelledPermanentShutdownStillRetiresOwnedPTYBeforeReturning(t *testing.T) {
	t.Parallel()
	m, _, _, ws := fixture(t)
	row := shell(t, m, ws, "while IFS= read -r line; do :; done")
	handle := m.LiveHandle(row.ID)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	killed, kept, e := m.ShutdownForRestart(ctx)
	if e != nil && !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	stillLive := m.IsLive(row.ID)
	// Clean up the expected RED's private child before reporting the defect.
	if stillLive {
		if _, e := m.ShutdownAll(context.Background()); e != nil {
			t.Fatal(e)
		}
	}
	exitCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	if _, e := handle.Wait(exitCtx); e != nil {
		t.Fatalf("owned child did not exit: %v", e)
	}
	if stillLive || killed != 1 || kept != 0 {
		t.Fatalf("cancellation skipped permanent process retirement: live=%v killed=%d kept=%d", stillLive, killed, kept)
	}
}

func TestPermanentShutdownRetiresChildEvenWhenPersistedRowDisappeared(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	row := shell(t, m, ws, "while IFS= read -r line; do :; done")
	handle := m.LiveHandle(row.ID)
	if e := repo.Delete(context.Background(), row.ID); e != nil {
		t.Fatal(e)
	}
	type result struct {
		killed int
		err    error
	}
	done := make(chan result, 1)
	go func() { k, _, e := m.ShutdownForRestart(context.Background()); done <- result{k, e} }()
	var answer result
	blocked := false
	select {
	case answer = <-done:
	case <-time.After(3 * time.Second):
		blocked = true
		_ = handle.Kill()
		answer = <-done
	}
	if blocked || answer.err != nil || answer.killed != 1 || m.IsLive(row.ID) {
		t.Fatalf("source emergency retirement depended on row: blocked=%v killed=%d err=%v live=%v", blocked, answer.killed, answer.err, m.IsLive(row.ID))
	}
}

func TestPermanentShutdownBoundsBusyLifecycleLockAndJoinsItsObserver(t *testing.T) {
	t.Parallel()
	m, _, _, ws := fixture(t)
	row := shell(t, m, ws, "while IFS= read -r line; do :; done")
	handle := m.LiveHandle(row.ID)
	slot := m.slot(row.ID)
	slot.lifecycle.Lock()
	var release sync.Once
	unlock := func() { release.Do(slot.lifecycle.Unlock) }
	defer unlock()
	done := make(chan error, 1)
	go func() { _, _, e := m.ShutdownForRestart(context.Background()); done <- e }()
	timedOut := false
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		timedOut = true
		unlock()
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	if timedOut {
		t.Fatal("shutdown waited unboundedly for lifecycle lock instead of source emergency retirement")
	}
	exitCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, e := handle.Wait(exitCtx); e != nil {
		t.Fatalf("busy-lock child remains alive: %v", e)
	}
	if m.IsLive(row.ID) {
		t.Fatal("busy-lock process remained tracked")
	}
}

func TestPermanentShutdownSharesFourSecondLockBudgetAcrossBusySessions(t *testing.T) {
	t.Parallel()
	m, _, _, ws := fixture(t)
	const count = 6
	slots := make([]*sessionState, 0, count)
	for i := 0; i < count; i++ {
		row := shell(t, m, ws, "while IFS= read -r line; do :; done")
		slot := m.slot(row.ID)
		slot.lifecycle.Lock()
		slots = append(slots, slot)
	}
	var release sync.Once
	unlock := func() {
		release.Do(func() {
			for _, slot := range slots {
				slot.lifecycle.Unlock()
			}
		})
	}
	defer unlock()
	type result struct {
		killed int
		err    error
	}
	done := make(chan result, 1)
	go func() { k, _, e := m.ShutdownForRestart(context.Background()); done <- result{k, e} }()
	var answer result
	timedOut := false
	select {
	case answer = <-done:
	case <-time.After(5500 * time.Millisecond):
		timedOut = true
		unlock()
		answer = <-done
	}
	if timedOut || answer.err != nil || answer.killed != count || m.LiveCount() != 0 {
		t.Fatalf("shared source shutdown budget failed: timedOut=%v killed=%d live=%d err=%v", timedOut, answer.killed, m.LiveCount(), answer.err)
	}
}
