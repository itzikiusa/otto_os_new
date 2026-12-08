package automation

import (
	"context"
	"encoding/json"
	"otto/internal/core"
	"otto/internal/workflows"
	"strings"
	"testing"
	"time"
)

func TestScheduledRecoveryIsExplicitReapsOrphansWithoutSettling(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	ctx := context.Background()
	v := serviceTask(t, o.Tasks)
	run, e := o.Tasks.CreateRun(ctx, NewRun{TaskID: v.ID, WorkspaceID: "ws", Trigger: "schedule"})
	must(t, e)
	before, e := o.Tasks.GetRun(ctx, run.ID)
	must(t, e)
	if before.Status != "running" {
		t.Fatal("constructor performed recovery")
	}
	reaped, reattached, e := s.ReapInterrupted(ctx)
	must(t, e)
	if reaped != 1 || reattached != 0 {
		t.Fatal(reaped, reattached)
	}
	got, e := o.Tasks.GetRun(ctx, run.ID)
	must(t, e)
	if got.Status != "error" || got.Error == nil || *got.Error != "interrupted by daemon restart" {
		t.Fatal(got)
	}
	task, e := o.Tasks.Get(ctx, v.ID)
	must(t, e)
	if task.LastRunAt != nil {
		t.Fatal("recovery spent occurrence", task)
	}
}
func TestScheduledRecoveryReattachesPersistedChildAndNeverReplaysIt(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	ctx := context.Background()
	input := DefaultScheduledTask("ws", "handoff")
	input.CreatedBy = pointer("owner")
	input.Kind = "workflow"
	task, e := o.Tasks.Create(ctx, input)
	must(t, e)
	parent, e := o.Tasks.AdmitRun(ctx, task, "schedule")
	must(t, e)
	wfRepo := workflows.NewStore(o.Tasks.store)
	wf, e := wfRepo.Create(ctx, "ws", "original child", "", "", workflows.Graph{}, "owner")
	must(t, e)
	child, e := o.Tasks.AdmitWorkflowHandoff(ctx, parent.ID, wf.ID, "ws", json.RawMessage(`{"source":"private recovery"}`))
	must(t, e)
	_, e = wfRepo.UpdateRun(ctx, child.ID, workflows.RunSuccess, []workflows.NodeRunState{}, nil, true)
	must(t, e)
	_, reattached, e := s.ReapInterrupted(ctx)
	must(t, e)
	if reattached != 1 {
		t.Fatal(reattached)
	}
	got := waitRun(t, o.Tasks, parent.ID, "ok")
	if got.WorkflowRunID == nil || *got.WorkflowRunID != child.ID || got.ReportPath == nil {
		t.Fatal(got)
	}
	var count int
	must(t, o.Tasks.store.Reader.QueryRow(`SELECT COUNT(*) FROM workflow_runs`).Scan(&count))
	if count != 1 {
		t.Fatal("child replayed", count)
	}
}
func TestScheduledRecoveryMalformedSnapshotSkipsDeliveryAndSettlement(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	ctx := context.Background()
	v := serviceTask(t, o.Tasks)
	parent, e := o.Tasks.AdmitRun(ctx, v, "schedule")
	must(t, e)
	must(t, o.Tasks.SetRunWorkflowRun(ctx, parent.ID, "private child"))
	_, e = o.Tasks.store.Writer.Exec(`UPDATE scheduled_task_runs SET admitted_task_json='{}' WHERE id=?`, parent.ID)
	must(t, e)
	_, _, e = s.ReapInterrupted(ctx)
	must(t, e)
	got := waitRun(t, o.Tasks, parent.ID, "error")
	if got.Error == nil || !strings.Contains(*got.Error, "delivery and schedule settlement skipped") || got.ReportPath != nil {
		t.Fatal(got)
	}
	after, e := o.Tasks.Get(ctx, v.ID)
	must(t, e)
	if after.LastRunAt != nil {
		t.Fatal(after)
	}
}
func TestScheduledRecoveryBlocksNewAdmissionsAndCloseCancelsPoolWait(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	ctx := context.Background()
	v := serviceTask(t, o.Tasks)
	// Writer has two connections by default. Restrict this fixture to one so
	// the admitted operation waits for a Go pool lease, not SQLite's separate
	// native busy-timeout while another connection holds a write transaction.
	o.Tasks.store.Writer.SetMaxOpenConns(1)
	tx, e := o.Tasks.store.Writer.BeginTx(ctx, nil)
	must(t, e)
	defer tx.Rollback()
	done := make(chan error, 1)
	go func() { _, _, e := s.ReapInterrupted(ctx); done <- e }()
	until := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		recovering := s.recovering
		s.mu.Unlock()
		if recovering {
			break
		}
		if time.Now().After(until) {
			t.Fatal("recovery did not enter")
		}
		time.Sleep(time.Millisecond)
	}
	_, e = s.SpawnRun(ctx, v, "manual")
	kind(t, e, core.Conflict)
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close failed to cancel/join recovery DB wait")
	}
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("canceled recovery succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("recovery outlived Close")
	}
	must(t, tx.Rollback())
	must(t, o.Tasks.store.Reader.Ping())
}
