package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/assistantrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/mcprepo"
	"testing"
)

func TestTaskActionCanonicalApprovalAndSingleReviewSettlement(t *testing.T) {
	memories, threads, _, owner := memoriesFixture(t)
	tasks, _ := NewTasks(threads)
	actions, e := NewTaskActions(tasks, memories)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	settings := DefaultRoutingSettings()
	settings.MemoryApproval = true
	if e = threads.SaveSettings(ctx, owner, settings); e != nil {
		t.Fatal(e)
	}
	req, e := tasks.RequestApproval(ctx, owner, nil, approvalArgs())
	if e != nil {
		t.Fatal(e)
	}
	done, e := actions.Act(ctx, identity.User{ID: owner}, req.Task.ID, "approve", DecisionReq{AlwaysAllow: true})
	if e != nil || done.State != "done" || ApprovalDecision(done.State, done.Result) != "approved" {
		t.Fatal(done, e)
	}
	var canonical struct {
		ApprovalID string `json:"mcp_approval_id"`
	}
	json.Unmarshal(req.Task.NeedsYou, &canonical)
	appr, e := mcprepo.NewApprovals(threads.o.Store).Get(ctx, canonical.ApprovalID)
	if e != nil || appr.Status != "approved" {
		t.Fatal(appr, e)
	}
	row, _, e := memories.RememberFromAgent(ctx, owner, nil, "review only one item", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	_, _, e = memories.RememberFromAgent(ctx, owner, nil, "review only one item", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	reviews, e := threads.repo.NeedsYou(ctx, owner)
	if e != nil || len(reviews) != 2 {
		t.Fatal(reviews, e)
	}
	if _, e = actions.Act(ctx, identity.User{ID: owner}, reviews[0].ID, "approve", DecisionReq{}); e != nil {
		t.Fatal(e)
	}
	remaining, e := threads.repo.NeedsYou(ctx, owner)
	if e != nil || len(remaining) != 1 {
		t.Fatal("source card settles only itself", remaining, e)
	}
	row, e = memories.GetOwned(ctx, owner, row.ID)
	if e != nil || row.State != "accepted" {
		t.Fatal(row, e)
	}
}
func TestTaskActionCapturedStopCannotCancelReplacementAndTakeoverRefusesStale(t *testing.T) {
	memories, threads, _, owner := memoriesFixture(t)
	tasks, _ := NewTasks(threads)
	actions, _ := NewTaskActions(tasks, memories)
	ctx := context.Background()
	thread, e := threads.repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	old := ClaimTurn(thread.ID)
	first, e := tasks.Create(ctx, owner, CreateTaskReq{Kind: "task", Title: "old", ThreadID: &thread.ID}, true)
	if e != nil {
		t.Fatal(e)
	}
	second, e := tasks.Create(ctx, owner, CreateTaskReq{Kind: "task", Title: "old takeover", ThreadID: &thread.ID}, true)
	if e != nil {
		t.Fatal(e)
	}
	old.Release()
	replacement := ClaimTurn(thread.ID)
	defer replacement.Release()
	done, e := actions.Act(ctx, identity.User{ID: owner}, first.ID, "cancel", DecisionReq{})
	if e != nil || done.State != "cancelled" || replacement.Context().Err() != nil {
		t.Fatal("stale cancel stopped replacement", done, e)
	}
	_, e = actions.Act(ctx, identity.User{ID: owner}, second.ID, "takeover", DecisionReq{})
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.Conflict || d.Detail != "this task no longer owns a running turn" || replacement.Context().Err() != nil {
		t.Fatal(e)
	}
}
func TestTaskQuestionAnswerIsDurableWhileAskingThreadStillBusy(t *testing.T) {
	memories, threads, _, owner := memoriesFixture(t)
	tasks, _ := NewTasks(threads)
	actions, _ := NewTaskActions(tasks, memories)
	ctx := context.Background()
	thread, e := threads.repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	claim := ClaimTurn(thread.ID)
	defer claim.Release()
	task, e := tasks.Create(ctx, owner, CreateTaskReq{Kind: "task", Title: "question", ThreadID: &thread.ID}, true)
	if e != nil {
		t.Fatal(e)
	}
	question := "Which fixture?"
	task, e = tasks.AgentUpdate(ctx, owner, &thread.ID, task.ID, "needs_you", nil, &question, nil)
	if e != nil {
		t.Fatal(e)
	}
	answer := " private one "
	task, e = actions.Act(ctx, identity.User{ID: owner}, task.ID, "approve", DecisionReq{Answer: &answer})
	if e != nil || task.State != "running" {
		t.Fatal(task, e)
	}
	var result struct {
		Answer   string
		Followup string
		Pending  bool `json:"followup_pending"`
	}
	if e = json.Unmarshal(task.Result, &result); e != nil || result.Answer != "private one" || !result.Pending || result.Followup != "Answer to your question “Which fixture?”: private one" {
		t.Fatal("owed answer lost", result, e)
	}
	if !IsInFlight(thread.ID) {
		t.Fatal("asking execution replaced")
	}
}
