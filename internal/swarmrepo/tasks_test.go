package swarmrepo

import (
	"context"
	"encoding/json"
	"testing"
)

func taskInput(swarm, status string) NewTask {
	return NewTask{ProjectID: "project", SwarmID: swarm, WorkspaceID: "ws", Title: "hand-added", Status: status, Priority: "medium", DependsOn: json.RawMessage(`[]`), Labels: json.RawMessage(`[]`), CreatedBy: "u"}
}

// Source swarm/tests.rs ready_tasks_picks_up_todo_excludes_backlog,
// bump_task_attempt_increments, claim_task_is_first_writer_wins_and_keeps_an_assignee,
// refund_task_attempt_never_goes_negative, set_task_status_if_is_a_compare_and_set.
func TestSourceTaskReadyClaimAttemptCAS(t *testing.T) {
	r := New(privateStore(t))
	ctx := context.Background()
	todo, e := r.CreateTask(ctx, taskInput("s", "todo"))
	if e != nil {
		t.Fatal(e)
	}
	if todo.Status != "todo" || todo.Attempts != 0 {
		t.Fatal(todo)
	}
	if _, e = r.CreateTask(ctx, taskInput("s", "backlog")); e != nil {
		t.Fatal(e)
	}
	ready, e := r.ReadyTasks(ctx, "s")
	if e != nil || len(ready) != 1 || ready[0].ID != todo.ID || ready[0].Status != "todo" {
		t.Fatal(ready, e)
	}
	for _, want := range []int64{1, 2} {
		n, e := r.BumpTaskAttempt(ctx, todo.ID)
		if e != nil || n != want {
			t.Fatal(n, e)
		}
	}
	got, e := r.GetTask(ctx, todo.ID)
	if e != nil || got.Attempts != 2 {
		t.Fatal(got, e)
	}
	for range 3 {
		if e = r.RefundTaskAttempt(ctx, todo.ID); e != nil {
			t.Fatal(e)
		}
	}
	got, e = r.GetTask(ctx, todo.ID)
	if e != nil || got.Attempts != 0 {
		t.Fatal(got, e)
	}
	a, b := "agent-a", "agent-b"
	won, e := r.ClaimTask(ctx, todo.ID, &a)
	if e != nil || !won {
		t.Fatal(won, e)
	}
	won, e = r.ClaimTask(ctx, todo.ID, &b)
	if e != nil || won {
		t.Fatal(won, e)
	}
	got, e = r.GetTask(ctx, todo.ID)
	if e != nil || got.Status != "in_progress" || got.AssigneeAgentID == nil || *got.AssigneeAgentID != a {
		t.Fatal(got, e)
	}
	x := taskInput("s", "todo")
	x.AssigneeAgentID = &a
	owned, e := r.CreateTask(ctx, x)
	if e != nil {
		t.Fatal(e)
	}
	if won, e = r.ClaimTask(ctx, owned.ID, &b); e != nil || !won {
		t.Fatal(won, e)
	}
	got, e = r.GetTask(ctx, owned.ID)
	if e != nil || *got.AssigneeAgentID != a {
		t.Fatal(got, e)
	}
	blocked, e := r.CreateTask(ctx, taskInput("s", "blocked"))
	if e != nil {
		t.Fatal(e)
	}
	if won, e = r.ClaimTask(ctx, blocked.ID, &a); e != nil || won {
		t.Fatal(won, e)
	}
	verifying, e := r.CreateTask(ctx, taskInput("s", "verifying"))
	if e != nil {
		t.Fatal(e)
	}
	if won, e = r.SetTaskStatusIf(ctx, verifying.ID, []string{"verifying"}, "blocked"); e != nil || !won {
		t.Fatal(won, e)
	}
	if won, e = r.SetTaskStatusIf(ctx, verifying.ID, []string{"verifying"}, "done"); e != nil || won {
		t.Fatal(won, e)
	}
	got, e = r.GetTask(ctx, verifying.ID)
	if e != nil || got.Status != "blocked" {
		t.Fatal(got, e)
	}
}
func TestTaskDependencyShapesAndPromptEditor(t *testing.T) {
	r := New(privateStore(t))
	ctx := context.Background()
	done, e := r.CreateTask(ctx, taskInput("s", "done"))
	if e != nil {
		t.Fatal(e)
	}
	input := taskInput("s", "todo")
	input.Priority = "urgent"
	input.DependsOn = json.RawMessage(`["` + done.ID + `",null,5]`)
	ok, e := r.CreateTask(ctx, input)
	if e != nil {
		t.Fatal(e)
	}
	input.DependsOn = json.RawMessage(`["missing"]`)
	if _, e = r.CreateTask(ctx, input); e != nil {
		t.Fatal(e)
	}
	input.DependsOn = json.RawMessage(`{}`)
	input.Priority = "low"
	if _, e = r.CreateTask(ctx, input); e != nil {
		t.Fatal(e)
	}
	rows, e := r.ReadyTasks(ctx, "s")
	if e != nil || len(rows) != 2 || rows[0].ID != ok.ID {
		t.Fatal(rows, e)
	}
	if e = r.SetTaskPromptEditor(ctx, ok.ID, "editor"); e != nil {
		t.Fatal(e)
	}
	edit, e := r.PromptEdit(ctx, PromptTask, ok.ID)
	if e != nil || edit == nil || edit.UserID != "editor" {
		t.Fatal(edit, e)
	}
	who, e := r.TaskPromptEditor(ctx, ok.ID)
	if e != nil || who == nil || *who != "editor" {
		t.Fatal(who, e)
	}
	if _, e = r.exec(ctx, "fixture", "UPDATE swarm_tasks SET prompt_updated_at='invalid' WHERE id=?", ok.ID); e != nil {
		t.Fatal(e)
	}
	edit, e = r.PromptEdit(ctx, PromptTask, ok.ID)
	if e != nil || edit == nil || edit.At.RFC3339() != "-262143-01-01T00:00:00+00:00" {
		t.Fatal(edit, e)
	}
}
