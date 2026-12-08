package automation

import (
	"context"
	"encoding/json"
	"otto/internal/chronotime"
	"testing"
	"time"
)

func dueServiceTask(t *testing.T, o ScheduledOptions) ScheduledTask {
	t.Helper()
	task := serviceTask(t, o.Tasks)
	task.Provider = "shell"
	task.AttachProof = false
	task.Schedule = json.RawMessage(`{"cadence":"once","run_at":"2020-01-01T00:00:00Z"}`)
	_, e := o.Tasks.store.Writer.Exec(`UPDATE scheduled_tasks SET provider='shell',attach_proof=0,schedule_json=? WHERE id=?`, string(task.Schedule), task.ID)
	must(t, e)
	return task
}
func awaitClaim(t *testing.T, s *ScheduledService, id string) {
	t.Helper()
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		s.mu.Lock()
		claimed := s.claims[id]
		s.mu.Unlock()
		if claimed {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("scheduled task was not claimed")
}
func TestScheduledSupervisorImmediateTickBusyAndStopLeavesRunningWork(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	task := dueServiceTask(t, o)
	release := occupyPermits(s)
	defer release()
	supervisor, e := s.StartSupervisor(context.Background())
	must(t, e)
	awaitClaim(t, s, task.ID)
	until := time.Now().Add(2 * time.Second)
	var runs []ScheduledTaskRun
	for time.Now().Before(until) {
		runs, e = o.Tasks.ListRuns(context.Background(), task.ID, 10)
		must(t, e)
		if len(runs) == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if len(runs) != 1 {
		t.Fatal(runs)
	}
	supervisor.Close()
	must(t, s.Tick(context.Background()))
	runs, e = o.Tasks.ListRuns(context.Background(), task.ID, 10)
	must(t, e)
	row, e := o.Tasks.Get(context.Background(), task.ID)
	must(t, e)
	if len(runs) != 1 || runs[0].Status != "running" || row.LastRunAt != nil || s.ActiveRuns() != 1 {
		t.Fatal(runs, row, s.ActiveRuns())
	}
	if !s.CancelRun(runs[0].ID) {
		t.Fatal("stopping supervisor canceled accepted work")
	}
	waitRun(t, o.Tasks, runs[0].ID, "canceled")
}
func TestScheduledTickStoppedDuringRealReaderWaitNeverLaunches(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	dueServiceTask(t, o)
	o.Tasks.store.Reader.SetMaxOpenConns(1)
	conn, e := o.Tasks.store.Reader.Conn(context.Background())
	must(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Tick(ctx) }()
	until := time.Now().Add(time.Second)
	for o.Tasks.store.Reader.Stats().WaitCount == 0 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if o.Tasks.store.Reader.Stats().WaitCount == 0 {
		conn.Close()
		cancel()
		t.Fatal("tick did not await reader")
	}
	cancel()
	must(t, conn.Close())
	must(t, <-done)
	var n int
	must(t, o.Tasks.store.Reader.QueryRow(`SELECT COUNT(*) FROM scheduled_task_runs`).Scan(&n))
	if n != 0 || s.ActiveRuns() != 0 {
		t.Fatal(n, s.ActiveRuns())
	}
}
func TestScheduledTickStopAfterCommittedAdmissionRetainsUnservedRow(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	task := dueServiceTask(t, o)
	// A real single-connection writer pool parks admission after the shared
	// in-flight claim. Supervisor stop must not turn this into execution.
	o.Tasks.store.Writer.SetMaxOpenConns(1)
	conn, e := o.Tasks.store.Writer.Conn(context.Background())
	must(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	must(t, s.Tick(ctx))
	awaitClaim(t, s, task.ID)
	until := time.Now().Add(time.Second)
	for o.Tasks.store.Writer.Stats().WaitCount == 0 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if o.Tasks.store.Writer.Stats().WaitCount == 0 {
		conn.Close()
		cancel()
		t.Fatal("admission did not await writer")
	}
	cancel()
	must(t, conn.Close())
	s.admissions.Wait()
	runs, e := o.Tasks.ListRuns(context.Background(), task.ID, 10)
	must(t, e)
	row, e := o.Tasks.Get(context.Background(), task.ID)
	must(t, e)
	if len(runs) != 1 || runs[0].Status != "running" || runs[0].SessionID != nil || row.LastRunAt != nil || s.ActiveRuns() != 0 {
		t.Fatal(runs, row, s.ActiveRuns())
	}
	n, _, e := s.ReapInterrupted(context.Background())
	must(t, e)
	if n != 1 {
		t.Fatal(n)
	}
	row, e = o.Tasks.Get(context.Background(), task.ID)
	must(t, e)
	if row.LastRunAt != nil {
		t.Fatal("reap consumed occurrence", row)
	}
}
func TestScheduledDueUsesSourceArmCreationAndOnceCursor(t *testing.T) {
	if parseTaskTime(pointer("2026-06-26T10:00:00+00:00")) == nil || parseTaskTime(pointer("not-a-time")) != nil {
		t.Fatal("source timestamp parse contract")
	}
	task := ScheduledTask{Schedule: json.RawMessage(`{"cadence":"once","run_at":"2020-01-01T00:00:00Z"}`), Timezone: "UTC", CreatedAt: "2026-01-01T00:00:00Z"}
	now, e := chronotime.ParseRFC3339("2026-02-01T00:00:00Z")
	must(t, e)
	if !scheduledDue(task, now) {
		t.Fatal("once arm must not suppress unfired shot")
	}
	task.LastRunAt = pointer("2026-01-02T00:00:00Z")
	if scheduledDue(task, now) {
		t.Fatal("spent once shot due")
	}
	task.Schedule = []byte(`{"cadence":"interval","every_min":60}`)
	task.LastRunAt = nil
	task.ArmedAt = pointer("2026-02-01T00:00:00Z")
	if scheduledDue(task, now) {
		t.Fatal("resumed interval fired missed occurrence")
	}
}
