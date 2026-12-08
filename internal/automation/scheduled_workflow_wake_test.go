package automation

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/events"
	"otto/internal/workflows"
	"testing"
	"time"
)

func workflowWakeFixture(t *testing.T) (*ScheduledService, *workflows.Store, workflows.WorkflowRun, *events.Bus) {
	t.Helper()
	tasks, _ := scheduledFixture(t)
	_, seedErr := tasks.store.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES('owner','private-wake-owner','none','2026-01-01T00:00:00Z')`)
	must(t, seedErr)
	bus, err := events.NewBus(4)
	must(t, err)
	t.Cleanup(bus.Close)
	s := &ScheduledService{o: ScheduledOptions{Tasks: tasks, Events: bus}}
	task := taskFixture(t, tasks)
	parent, err := tasks.AdmitRun(context.Background(), task, "manual")
	must(t, err)
	repo := workflows.NewStore(tasks.store)
	wf, err := repo.Create(context.Background(), "ws", "wake fixture", "", "", workflows.Graph{}, "owner")
	must(t, err)
	child, err := tasks.AdmitWorkflowHandoff(context.Background(), parent.ID, wf.ID, "ws", json.RawMessage(`{}`))
	must(t, err)
	if child == nil {
		t.Fatal("actual handoff missing")
	}
	return s, repo, *child, bus
}
func finishWakeChild(t *testing.T, repo *workflows.Store, id string) {
	t.Helper()
	_, err := repo.UpdateRun(context.Background(), id, workflows.RunSuccess, []workflows.NodeRunState{}, nil, true)
	must(t, err)
}
func awaitWakeResult(t *testing.T, done <-chan executionResult, limit time.Duration) executionResult {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(limit):
		t.Fatal("durable completion waited for polling delay")
		return executionResult{}
	}
}
func TestScheduledWorkflowWakeAlreadyTerminalReadsWithoutDelay(t *testing.T) {
	s, repo, child, _ := workflowWakeFixture(t)
	finishWakeChild(t, repo, child.ID)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out := s.waitWorkflow(ctx, "wake fixture", child.ID)
	if out.Failure != nil || out.Report == nil || out.WorkflowRunID == nil || *out.WorkflowRunID != child.ID || out.Attempts != 1 {
		t.Fatalf("already committed child not reported: %+v", out)
	}
}
func TestScheduledWorkflowWakeCommittedChildCompletesWithoutPollingDelay(t *testing.T) {
	s, repo, child, bus := workflowWakeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan executionResult, 1)
	go func() { done <- s.waitWorkflow(ctx, "wake fixture", child.ID) }()
	// An unrelated global event must never become durable completion authority.
	_, err := bus.Publish(events.WorkflowRunUpdated{RunID: child.ID, Status: "success"})
	if err != nil && !errors.Is(err, events.ErrNoSubscribers) {
		t.Fatal(err)
	}
	// Even a spurious targeted postcommit hint cannot replace SQLite authority.
	repo.AnnounceCancel(child.ID)
	select {
	case out := <-done:
		t.Fatalf("forged event settled pending child: %+v", out)
	case <-time.After(25 * time.Millisecond):
	}
	finishWakeChild(t, repo, child.ID)
	out := awaitWakeResult(t, done, time.Second)
	if out.Failure != nil || out.Report == nil || out.Attempts != 1 {
		t.Fatalf("committed completion not reported: %+v", out)
	}
}
func TestScheduledWorkflowWakeFallbackWithoutNotification(t *testing.T) {
	s, _, child, bus := workflowWakeFixture(t)
	// The optional event bus/driver cannot be required for persisted recovery.
	s.o.Events = nil
	bus.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan executionResult, 1)
	go func() { done <- s.waitWorkflow(ctx, "wake fixture", child.ID) }()
	time.Sleep(30 * time.Millisecond)
	// Bulk SQL intentionally bypasses Store notification hooks.
	_, err := s.o.Tasks.store.Writer.Exec(`UPDATE workflow_runs SET status='success' WHERE id=?`, child.ID)
	must(t, err)
	out := awaitWakeResult(t, done, 3*time.Second)
	if out.Failure != nil || out.Report == nil {
		t.Fatalf("fallback lost durable completion: %+v", out)
	}
}
func TestScheduledWorkflowWakeCancellationPreservesChild(t *testing.T) {
	s, repo, child, _ := workflowWakeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan executionResult, 1)
	go func() { done <- s.waitWorkflow(ctx, "wake fixture", child.ID) }()
	cancel()
	out := awaitWakeResult(t, done, time.Second)
	if !out.Canceled || out.Failure == nil {
		t.Fatalf("owner cancellation lost: %+v", out)
	}
	got, err := repo.GetRun(context.Background(), child.ID)
	must(t, err)
	if got.Status != workflows.RunPending {
		t.Fatal("waiter canceled recoverable child", got.Status)
	}
}
