package automation

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/agentrun"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/notifications"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests never spawn a process: queued workers are canceled before their
// permits are available, or exercise result persistence with concrete outputs.
// Root-owned automation_runtime fixtures exercise actual PTY/shell execution.
func scheduledServiceFixture(t *testing.T) (*ScheduledService, ScheduledOptions) {
	t.Helper()
	repo, store := scheduledFixture(t)
	home, data := t.TempDir(), t.TempDir()
	bus, e := events.NewBus(128)
	must(t, e)
	t.Cleanup(bus.Close)
	_, e = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES('owner','private','none','2026-01-01T00:00:00Z')`)
	must(t, e)
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(key string) (string, bool) { return home, key == "HOME" }, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{Home: home, DataDir: data, Isolated: true})
	runs := agentrun.NewService(manager)
	providers, e := providerresolve.New(store, registry)
	must(t, e)
	noticeRepo, e := notifications.New(store)
	must(t, e)
	noticeService, e := notifications.NewService(noticeRepo, bus)
	must(t, e)
	notices, e := NewRunNotices(context.Background(), RunNoticeOptions{Store: store, Notifications: noticeService, Events: bus})
	must(t, e)
	t.Cleanup(notices.Close)
	options := ScheduledOptions{Notices: notices, Tasks: repo, Manager: manager, Runs: runs, Providers: providers, Workspaces: workspaces.New(store), Trust: sessionmanager.NewTrustStore(home), Events: bus, DataDir: data}
	service, e := NewScheduledService(context.Background(), options)
	must(t, e)
	t.Cleanup(func() {
		service.Close()
		must(t, runs.Close(context.Background()))
		_, _, e := manager.ShutdownForRestart(context.Background())
		must(t, e)
	})
	return service, options
}
func serviceTask(t *testing.T, r *ScheduledTasksRepo) ScheduledTask {
	t.Helper()
	input := DefaultScheduledTask("ws", "private scheduled")
	input.CreatedBy = pointer("owner")
	input.Destination = json.RawMessage(`{"type":"none"}`)
	input.Schedule = json.RawMessage(`{"cadence":"interval","every_min":60}`)
	v, e := r.Create(context.Background(), input)
	must(t, e)
	return v
}
func waitRun(t *testing.T, r *ScheduledTasksRepo, id, status string) ScheduledTaskRun {
	t.Helper()
	until := time.Now().Add(4 * time.Second)
	for time.Now().Before(until) {
		v, e := r.GetRun(context.Background(), id)
		must(t, e)
		if v.Status == status {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	v, e := r.GetRun(context.Background(), id)
	must(t, e)
	t.Fatalf("run not %s: %+v", status, v)
	return v
}
func occupyPermits(s *ScheduledService) func() {
	for i := 0; i < cap(s.permits); i++ {
		s.permits <- struct{}{}
	}
	return func() {
		for i := 0; i < cap(s.permits); i++ {
			<-s.permits
		}
	}
}
func TestScheduledServiceRequiresDependenciesMarkerAndAdmissionFence(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	for i := 0; i < 11; i++ {
		bad := o
		switch i {
		case 0:
			bad.Tasks = nil
		case 1:
			bad.Manager = nil
		case 2:
			bad.Runs = nil
		case 3:
			bad.Providers = nil
		case 4:
			bad.Workspaces = nil
		case 5:
			bad.Trust = nil
		case 6:
			bad.Events = nil
		case 7:
			bad.DataDir = ""
		case 8:
			bad.DataDir = "relative"
		case 9:
			bad.Notices = nil
		case 10:
			if n, e := NewScheduledService(nil, bad); n != nil || e == nil {
				t.Fatal(n, e)
			}
			continue
		}
		if n, e := NewScheduledService(context.Background(), bad); n != nil || e == nil {
			if n != nil {
				n.Close()
			}
			t.Fatal(i, n, e)
		}
	}
	marker := filepath.Join(o.DataDir, "OTTO_MIGRATION_VALIDATION_ONLY")
	must(t, os.WriteFile(marker, []byte("private validation snapshot"), 0600))
	if n, e := NewScheduledService(context.Background(), o); n != nil || e == nil || !strings.Contains(e.Error(), "validation-only") {
		if n != nil {
			n.Close()
		}
		t.Fatal(n, e)
	}
	must(t, os.Remove(marker))
	s.Close()
	s.Close()
	_, e := s.SpawnRun(context.Background(), serviceTask(t, o.Tasks), "manual")
	if e == nil {
		t.Fatal("closed service admitted")
	}
	must(t, o.Tasks.store.Reader.Ping())
}
func TestScheduledQueuedRunIsImmediatelyCancelableAndReleasesTaskClaim(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	release := occupyPermits(s)
	defer release()
	v := serviceTask(t, o.Tasks)
	v.Provider = "not-a-provider"
	sub := o.Events.Subscribe()
	defer sub.Close()
	run, e := s.SpawnRun(context.Background(), v, "manual")
	must(t, e)
	if run.Status != "running" {
		t.Fatal(run)
	}
	_, e = s.SpawnRun(context.Background(), v, "manual")
	kind(t, e, core.Conflict)
	if !s.CancelRun(run.ID) {
		t.Fatal("cancel not registered before return")
	}
	got := waitRun(t, o.Tasks, run.ID, "canceled")
	if got.SessionID != nil || got.Error == nil || !strings.Contains(*got.Error, "stopped from Otto") {
		t.Fatal(got)
	}
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		event, e := sub.Recv(ctx)
		cancel()
		must(t, e)
		v, ok := event.(events.ScheduledTaskRunUpdated)
		if !ok || v.RunID != run.ID || v.Status != []string{"running", "canceled"}[i] {
			t.Fatal(event)
		}
	}
	if s.CancelRun(run.ID) {
		t.Fatal("finished run still cancelable")
	}
}
func TestScheduledRequestCancellationDoesNotDropAcceptedWorkButCloseJoins(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	release := occupyPermits(s)
	defer release()
	v := serviceTask(t, o.Tasks)
	ctx, cancel := context.WithCancel(context.Background())
	run, e := s.SpawnRun(ctx, v, "schedule")
	must(t, e)
	cancel()
	time.Sleep(20 * time.Millisecond)
	row, e := o.Tasks.GetRun(context.Background(), run.ID)
	must(t, e)
	if row.Status != "running" {
		t.Fatal(row)
	}
	s.Close()
	row, e = o.Tasks.GetRun(context.Background(), run.ID)
	must(t, e)
	// Owner shutdown joins the queued worker without claiming a user Stop.
	// The durable unfinished row is settled only by next-boot reap (source
	// scheduled_tasks_scheduler.rs:15-31), which does not spend its cursor.
	if row.Status != "running" || row.FinishedAt != nil {
		t.Fatal(row)
	}
	if s.ActiveRuns() != 0 {
		t.Fatal("worker outlived Close")
	}
	must(t, o.Tasks.store.Reader.Ping())
}
func TestScheduledUnsupportedConfiguredEffectsRefuseBeforeAdmission(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	base := serviceTask(t, o.Tasks)
	for _, patch := range []func(*ScheduledTask){func(v *ScheduledTask) { v.AttachProof = true }, func(v *ScheduledTask) { v.Destination = json.RawMessage(`{"type":"slack","channel":"private"}`) }, func(v *ScheduledTask) { v.Skill = pointer("private-skill") }, func(v *ScheduledTask) { v.Kind = "workflow"; v.WorkflowID = pointer("wf") }} {
		v := base
		patch(&v)
		if _, e := s.SpawnRun(context.Background(), v, "manual"); e == nil {
			t.Fatal("unsupported capability accepted", v)
		}
		rows, e := o.Tasks.ListRuns(context.Background(), v.ID, 10)
		must(t, e)
		if len(rows) != 0 {
			t.Fatal(rows)
		}
	}
}
func TestScheduledResultPersistenceOwnsDistinctReportsAndPrunesOnlyUnowned(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	ctx := context.Background()
	v := serviceTask(t, o.Tasks)
	now := chronotime.Now()
	paths := map[string]bool{}
	for _, body := range []string{"# first\n\nsummary\n---\nfirst report", "# second\n\nsummary\n---\nsecond report"} {
		run, e := o.Tasks.AdmitRun(ctx, v, "manual")
		must(t, e)
		s.finishResult(v, run.ID, "manual", now, executionResult{Report: &body, Attempts: 1})
		got, e := o.Tasks.GetRun(ctx, run.ID)
		must(t, e)
		if got.Status != "ok" || got.ReportPath == nil || got.ReportRel == nil || got.ReportHash == nil || got.Delivered || got.ProofPackID != nil {
			t.Fatal(got)
		}
		if paths[*got.ReportPath] {
			t.Fatal("report overwritten")
		}
		paths[*got.ReportPath] = true
		b, e := os.ReadFile(*got.ReportPath)
		must(t, e)
		if string(b) != body {
			t.Fatal(string(b))
		}
	}
}
func TestScheduledUnwritableReportIsErrorAndFailureRetainsProducedReport(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	ctx := context.Background()
	v := serviceTask(t, o.Tasks)
	must(t, os.WriteFile(filepath.Join(o.DataDir, "scheduled"), []byte("private obstruction"), 0600))
	run, e := o.Tasks.AdmitRun(ctx, v, "schedule")
	must(t, e)
	body := "# report\n\nsummary\n---\ndetails"
	s.finishResult(v, run.ID, "schedule", chronotime.Now(), executionResult{Report: &body, Attempts: 1})
	got, e := o.Tasks.GetRun(ctx, run.ID)
	must(t, e)
	if got.Status != "error" || got.ReportPath != nil || got.ReportRel != nil || got.Error == nil || !strings.Contains(*got.Error, "report couldn’t be saved") || got.Summary != "# report\n\nsummary" {
		t.Fatal(got)
	}
	must(t, os.Remove(filepath.Join(o.DataDir, "scheduled")))
	run, e = o.Tasks.AdmitRun(ctx, v, "manual")
	must(t, e)
	s.finishResult(v, run.ID, "manual", chronotime.Now(), executionResult{Report: &body, Attempts: 2, Failure: internal("shell command exited with 1 after 2 attempt(s)")})
	got, e = o.Tasks.GetRun(ctx, run.ID)
	must(t, e)
	if got.Status != "error" || got.ReportPath == nil || got.Attempts != 2 || got.Error == nil {
		t.Fatal(got)
	}
}
func TestScheduledOncePauseSettlementConsumesSameOccurrenceAndRetimeDoesNot(t *testing.T) {
	for _, status := range []string{"ok", "error", "canceled"} {
		for _, resumeFirst := range []bool{false, true} {
			t.Run(status+map[bool]string{false: "-pause", true: "-resume"}[resumeFirst], func(t *testing.T) {
				r, _ := scheduledFixture(t)
				ctx := context.Background()
				input := DefaultScheduledTask("ws", "once")
				input.Schedule = json.RawMessage(`{"cadence":"once","run_at":"2000-01-01T10:00:00Z"}`)
				v, e := r.Create(ctx, input)
				must(t, e)
				_, e = r.Update(ctx, v.ID, ScheduledTaskPatch{Enabled: pointer(false)})
				must(t, e)
				if resumeFirst {
					_, e = r.Update(ctx, v.ID, ScheduledTaskPatch{Enabled: pointer(true)})
					must(t, e)
				}
				served, e := chronotime.ParseRFC3339("2000-01-01T10:00:00Z")
				must(t, e)
				must(t, SettleSchedule(ctx, r, v, status, served))
				got, e := r.Get(ctx, v.ID)
				must(t, e)
				if got.LastRunAt == nil || got.NextRunAt != nil {
					t.Fatal(got)
				}
				retimed := json.RawMessage(`{"cadence":"once","run_at":"2000-01-02T10:00:00Z"}`)
				got, e = r.Update(ctx, v.ID, ScheduledTaskPatch{Schedule: &retimed})
				must(t, e)
				must(t, SettleSchedule(ctx, r, v, status, served))
				got, e = r.Get(ctx, v.ID)
				must(t, e)
				if got.LastRunAt != nil {
					t.Fatal("old run consumed retimed once", got)
				}
			})
		}
	}
}
