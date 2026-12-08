package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/assistantrepo"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"strings"
	"testing"
)

func TestTaskCreationCapturesActualExecutionAndOwnedThread(t *testing.T) {
	threads, repo, _, owner, _ := threadsFixture(t)
	tasks, e := NewTasks(threads)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	thread, e := repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	claim := ClaimTurn(thread.ID)
	defer claim.Release()
	task, e := tasks.Create(ctx, owner, CreateTaskReq{Title: "  inspect fixture  ", Kind: "task", ThreadID: &thread.ID}, true)
	if e != nil || task.State != "running" || task.Title != "inspect fixture" || task.ThreadExecutionID == nil || *task.ThreadExecutionID != claim.ID() {
		t.Fatal(task, e)
	}
	turns, e := repo.ListTurns(ctx, thread.ID, nil, 10)
	if e != nil || len(turns) != 1 || turns[0].Text != "Task: inspect fixture" {
		t.Fatal(turns, e)
	}
	_, e = tasks.Create(ctx, "other", CreateTaskReq{Title: "x", Kind: "task", ThreadID: &thread.ID}, false)
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.NotFound {
		t.Fatal("cross owner", e)
	}
}
func TestTaskReminderRichTimeAndValidationOrder(t *testing.T) {
	now, e := chronotime.ParseRFC3339("2026-10-23T10:00:00+00:00")
	if e != nil {
		t.Fatal(e)
	}
	_, at, e := ResolveRunAt("2026-10-23T09:59:00Z", "UTC", now)
	if e != nil || at.RFC3339() != "2026-10-23T09:59:00+00:00" {
		t.Fatal(at, e)
	}
	_, _, e = ResolveRunAt("2026-10-23T09:58:59Z", "UTC", now)
	if e == nil || e.Error() != "run_at is in the past" {
		t.Fatal(e)
	}
	_, at, e = ResolveRunAt("2026-10-23T12:00", "Europe/Paris", now)
	if e != nil || at.RFC3339() != "2026-10-23T10:00:00+00:00" {
		t.Fatal(at, e)
	}
	threads, _, _, owner, _ := threadsFixture(t)
	tasks, _ := NewTasks(threads)
	_, e = tasks.Create(context.Background(), owner, CreateTaskReq{Kind: "unknown", Title: " "}, false)
	var d core.Error
	if !errors.As(e, &d) || d.Detail != "title is required" {
		t.Fatal("validation order", e)
	}
	_, e = tasks.Create(context.Background(), owner, CreateTaskReq{Kind: "reminder", Title: "x"}, false)
	if !errors.As(e, &d) || d.Detail != "a reminder needs run_at" {
		t.Fatal(e)
	}
}
func TestTaskAgentUpdateAuthorityAndCapturedReplacement(t *testing.T) {
	threads, repo, _, owner, _ := threadsFixture(t)
	tasks, _ := NewTasks(threads)
	ctx := context.Background()
	thread, e := repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	claim := ClaimTurn(thread.ID)
	task, e := tasks.Create(ctx, owner, CreateTaskReq{Kind: "task", Title: "private", ThreadID: &thread.ID}, true)
	if e != nil {
		t.Fatal(e)
	}
	claim.Release()
	next := ClaimTurn(thread.ID)
	defer next.Release()
	question := "  Which one?  "
	choices := json.RawMessage(`["a","b","c","d","e","f","g","h","i"]`)
	updated, e := tasks.AgentUpdate(ctx, owner, &thread.ID, task.ID, "needs_you", nil, &question, choices)
	if e != nil || updated.ThreadExecutionID == nil || *updated.ThreadExecutionID != claim.ID() {
		t.Fatal(updated, e)
	}
	var needs struct {
		Prompt  string
		Options []string
	}
	if e = json.Unmarshal(updated.NeedsYou, &needs); e != nil || needs.Prompt != "Which one?" || len(needs.Options) != 8 {
		t.Fatal(needs, e)
	}
	updated, e = tasks.AgentUpdate(ctx, owner, &thread.ID, task.ID, "running", nil, nil, nil)
	if e != nil || updated.ThreadExecutionID == nil || *updated.ThreadExecutionID != next.ID() {
		t.Fatal("explicit update did not bind replacement", updated, e)
	}
	approval, e := repo.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: owner, ThreadID: &thread.ID, Kind: "approval", State: "needs_you", Title: "approval", NeedsYou: json.RawMessage(`{"kind":"approval"}`)})
	if e != nil {
		t.Fatal(e)
	}
	_, e = tasks.AgentUpdate(ctx, owner, &thread.ID, approval.ID, "done", json.RawMessage(`{"decision":"approved"}`), nil, nil)
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.Forbidden || !strings.Contains(d.Detail, "card") {
		t.Fatal("agent bypassed card", e)
	}
	_, e = tasks.AgentUpdate(ctx, owner, nil, task.ID, "done", nil, nil, nil)
	if !errors.As(e, &d) || d.Kind != core.Forbidden {
		t.Fatal("cross thread", e)
	}
}

func TestTaskEventsOnlyPublishNeedsWhenQueueMembershipChanges(t *testing.T) {
	threads, _, _, owner, bus := threadsFixture(t)
	tasks, _ := NewTasks(threads)
	ctx := context.Background()
	sub := bus.Subscribe()
	defer sub.Close()
	assertEvents := func(wantTask, wantNeeds int) {
		t.Helper()
		tasks, needs := 0, 0
		for {
			event, e := sub.TryRecv()
			if e != nil {
				break
			}
			switch event.(type) {
			case events.AssistantTaskUpdate:
				tasks++
			case events.AssistantNeedsYou:
				needs++
			default:
				t.Fatalf("unexpected event %T", event)
			}
		}
		if tasks != wantTask || needs != wantNeeds {
			t.Fatalf("events task=%d needs=%d; want %d/%d", tasks, needs, wantTask, wantNeeds)
		}
	}
	task, e := tasks.Create(ctx, owner, CreateTaskReq{Kind: "task", Title: "queued"}, false)
	if e != nil {
		t.Fatal(e)
	}
	assertEvents(1, 0)
	_, e = tasks.AgentUpdate(ctx, owner, nil, task.ID, "running", nil, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	assertEvents(1, 0)
	question := "Which?"
	_, e = tasks.AgentUpdate(ctx, owner, nil, task.ID, "needs_you", nil, &question, nil)
	if e != nil {
		t.Fatal(e)
	}
	assertEvents(1, 1)
	_, e = tasks.AgentUpdate(ctx, owner, nil, task.ID, "needs_you", nil, &question, nil)
	if e != nil {
		t.Fatal(e)
	}
	assertEvents(1, 0)
	_, e = tasks.AgentUpdate(ctx, owner, nil, task.ID, "done", nil, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	assertEvents(1, 1)
}
