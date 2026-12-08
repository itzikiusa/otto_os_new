package swarmrepo

import (
	"context"
	"encoding/json"
	"testing"
)

func goalInput(s string) NewGoal {
	return NewGoal{SwarmID: s, WorkspaceID: "ws", Kind: "task", Title: "check", MaxRetries: 2, Blocking: true, CreatedBy: "u"}
}

// Source replace_standing_goals_swaps_the_set, task_delete_and_board_clear_remove_task_goals.
func TestSourceGoalsBoardClearAndPromptOwnership(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	s, e := r.CreateSwarm(ctx, swarmInput())
	if e != nil {
		t.Fatal(e)
	}
	p, e := r.CreateProject(ctx, projectInput(s.ID, nil))
	if e != nil {
		t.Fatal(e)
	}
	in := taskInput(s.ID, "todo")
	in.ProjectID = p.ID
	task, e := r.CreateTask(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	g := goalInput(s.ID)
	g.ProjectID = &p.ID
	g.TaskID = &task.ID
	goal, e := r.CreateGoalBy(ctx, g, ptr("editor"))
	if e != nil || goal.Status != "pending" || goal.Iterations != 0 {
		t.Fatal(goal, e)
	}
	edit, e := r.PromptEdit(ctx, PromptTask, task.ID)
	if e != nil || edit == nil || edit.UserID != "editor" {
		t.Fatal(edit, e)
	}
	g.TaskID = nil
	pg, e := r.CreateGoal(ctx, g)
	if e != nil {
		t.Fatal(e)
	}
	stand := goalInput(s.ID)
	stand.Title = "first"
	rows, e := r.ReplaceStandingGoalsBy(ctx, s.ID, []NewGoal{stand}, ptr("swarm-editor"))
	if e != nil || len(rows) != 1 || rows[0].Kind != "standing" || rows[0].TaskID != nil || rows[0].ProjectID != nil {
		t.Fatal(rows, e)
	}
	edit, e = r.PromptEdit(ctx, PromptSwarm, s.ID)
	if e != nil || edit == nil || edit.UserID != "swarm-editor" {
		t.Fatal(edit, e)
	}
	rows, e = r.ReplaceStandingGoals(ctx, s.ID, []NewGoal{})
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	msg, e := r.CreateMessage(ctx, NewMessage{SwarmID: s.ID, WorkspaceID: "ws", ProjectID: &p.ID, Body: "hello", Kind: "note", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	board, e := r.BoardForAgent(ctx, s.ID, "a", 10)
	if e != nil || len(board) != 1 || board[0].ID != msg.ID {
		t.Fatal(board, e)
	}
	n, m, e := r.ClearProjectBoard(ctx, p.ID)
	if e != nil || n != 1 || m != 1 {
		t.Fatal(n, m, e)
	}
	if _, e = r.GetGoal(ctx, goal.ID); e == nil {
		t.Fatal("orphan task goal")
	}
	if _, e = r.GetGoal(ctx, pg.ID); e != nil {
		t.Fatal("project goal removed", e)
	}
}
func TestTriggerFilteringAndTriState(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	v, e := r.CreateTrigger(ctx, NewTrigger{SwarmID: "s", WorkspaceID: "ws", Channel: "telegram", MatchChat: "chat", Enabled: true, CreatedBy: "u", RepoPath: ptr("/private")})
	if e != nil {
		t.Fatal(e)
	}
	rows, e := r.FindTriggers(ctx, "ws", "telegram")
	if e != nil || len(rows) != 1 || rows[0].ID != v.ID {
		t.Fatal(rows, e)
	}
	v, e = r.UpdateTrigger(ctx, v.ID, TriggerPatch{RepoPath: ptr[*string](nil), Enabled: ptr(false)})
	if e != nil || v.RepoPath != nil || v.Enabled {
		t.Fatal(v, e)
	}
	rows, e = r.FindTriggers(ctx, "ws", "telegram")
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
