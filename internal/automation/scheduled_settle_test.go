package automation

import (
	"context"
	"otto/internal/chronotime"
	"strings"
	"testing"
	"time"
)

func scheduledSettleFault(t *testing.T) (*ScheduledService, ScheduledTask, *settleAttemptWitness) {
	t.Helper()
	s, o := scheduledServiceFixture(t)
	task := serviceTask(t, o.Tasks)
	witness := witnessSettleAttempts(t, s)
	s.settleHold = 2 * time.Second // Source cfg(test) SETTLE_HOLD; production remains60s.
	_, e := o.Tasks.store.Writer.Exec(`CREATE TRIGGER settle_fault BEFORE UPDATE OF last_run_at ON scheduled_tasks BEGIN SELECT otto_test_settle_attempt(); SELECT RAISE(ABORT, 'injected cursor failure'); END`)
	must(t, e)
	return s, task, witness
}
func TestScheduledSourceSettleRetryRecoversTransientCursorFault(t *testing.T) {
	s, task, witness := scheduledSettleFault(t)
	clock := newSettleClock()
	s.settleWait = clock.wait
	served, e := chronotime.ParseRFC3339("2099-10-05T10:02:00Z")
	must(t, e)
	done := make(chan struct{})
	go func() { defer close(done); s.settle(task, "ok", served) }()
	defer func() {
		_, _ = s.o.Tasks.store.Writer.Exec(`DROP TRIGGER IF EXISTS settle_fault`)
		clock.stop()
		<-done
	}()
	driveTransientSettleFault(t, clock, witness, done)
	row, e := s.o.Tasks.Get(context.Background(), task.ID)
	must(t, e)
	if row.LastRunAt != nil {
		t.Fatal("fault did not hold cursor", row)
	}
	_, e = s.o.Tasks.store.Writer.Exec(`DROP TRIGGER settle_fault`)
	must(t, e)
	clock.advance(300*time.Millisecond - time.Nanosecond)
	settleStillWaiting(t, done)
	clock.advance(time.Nanosecond)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("transient fault was not retried before hold")
	}
	row, e = s.o.Tasks.Get(context.Background(), task.ID)
	must(t, e)
	if row.LastRunAt == nil || *row.LastRunAt != served.RFC3339() {
		t.Fatal(row)
	}
}
func TestScheduledSourceSettleFinalAttemptAfterFiveFaultsAndHold(t *testing.T) {
	s, task, witness := scheduledSettleFault(t)
	clock := newSettleClock()
	s.settleWait = clock.wait
	served, e := chronotime.ParseRFC3339("2099-10-05T10:02:00Z")
	must(t, e)
	done := make(chan struct{})
	go func() { defer close(done); s.settle(task, "error", served) }()
	defer func() {
		_, _ = s.o.Tasks.store.Writer.Exec(`DROP TRIGGER IF EXISTS settle_fault`)
		clock.stop()
		<-done
	}()
	// Same source boundary: fifth attempt at2s, hold begins3s and ends5s.
	drivePersistentSettleFault(t, clock, witness, done)
	row, e := s.o.Tasks.Get(context.Background(), task.ID)
	must(t, e)
	if row.LastRunAt != nil {
		t.Fatal("persistent fault advanced cursor", row)
	}
	_, e = s.o.Tasks.store.Writer.Exec(`DROP TRIGGER settle_fault`)
	must(t, e)
	clock.advance(1500*time.Millisecond - time.Nanosecond)
	settleStillWaiting(t, done)
	clock.advance(time.Nanosecond)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("post-hold final attempt never settled")
	}
	row, e = s.o.Tasks.Get(context.Background(), task.ID)
	must(t, e)
	if row.LastRunAt == nil || *row.LastRunAt != served.RFC3339() {
		t.Fatal(row)
	}
}
func TestScheduledSourceRecordFinishMinimalErrorFallback(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	task := serviceTask(t, o.Tasks)
	run, e := o.Tasks.AdmitRun(context.Background(), task, "manual")
	must(t, e)
	_, e = o.Tasks.store.Writer.Exec(`CREATE TRIGGER reject_full_finish BEFORE UPDATE ON scheduled_task_runs WHEN NEW.summary != '' BEGIN SELECT RAISE(ABORT, 'injected finish failure'); END`)
	must(t, e)
	s.recordFinish(run.ID, FinishRun{Status: "ok", Summary: "all good"})
	row, e := o.Tasks.GetRun(context.Background(), run.ID)
	must(t, e)
	if row.Status != "error" || row.Error == nil || !strings.Contains(*row.Error, "couldn’t be saved") || !strings.Contains(*row.Error, "injected finish failure") {
		t.Fatal(row)
	}
}
