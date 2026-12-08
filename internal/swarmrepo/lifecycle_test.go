package swarmrepo

import (
	"context"
	"encoding/json"
	"testing"
)

// Source SQL integration controls beyond the original examples: use every real
// domain, prove cascade boundaries and atomic goal/provenance rollback.
func TestRepositoryLifecycleAndGoalOwnership(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	s := activeSourceSwarm(t, r)
	swarms, e := r.ListAllActiveSwarms(ctx)
	sourceOK(t, e)
	sourceEq(t, len(swarms), 1)
	schedule := json.RawMessage(`{"enabled":true}`)
	a, e := r.CreateAgent(ctx, agentInput(s.ID, &schedule))
	sourceOK(t, e)
	agents, e := r.ListAgents(ctx, s.ID)
	sourceOK(t, e)
	sourceEq(t, len(agents), 1)
	agents, e = r.ListScheduledAgents(ctx)
	sourceOK(t, e)
	sourceEq(t, len(agents), 1)
	p, e := r.CreateProject(ctx, projectInput(s.ID, nil))
	sourceOK(t, e)
	input := taskInput(s.ID, "todo")
	input.ProjectID = p.ID
	task, e := r.CreateTask(ctx, input)
	sourceOK(t, e)
	input.ParentTaskID = &task.ID
	child, e := r.CreateTask(ctx, input)
	sourceOK(t, e)
	complete, e := r.ChildrenComplete(ctx, task.ID)
	sourceOK(t, e)
	sourceEq(t, complete, false)
	_, e = r.UpdateTask(ctx, child.ID, TaskPatch{Status: ptr("cancelled")})
	sourceOK(t, e)
	complete, e = r.ChildrenComplete(ctx, task.ID)
	sourceOK(t, e)
	sourceEq(t, complete, true)
	complete, e = r.ChildrenComplete(ctx, child.ID)
	sourceOK(t, e)
	sourceEq(t, complete, false)
	tasks, e := r.ListTasks(ctx, p.ID)
	sourceOK(t, e)
	sourceEq(t, len(tasks), 2)
	tasks, e = r.ListTasksForSwarm(ctx, s.ID)
	sourceOK(t, e)
	sourceEq(t, len(tasks), 2)
	g := goalInput(s.ID)
	g.TaskID = &task.ID
	g.ProjectID = &p.ID
	goal, e := r.CreateGoal(ctx, g)
	sourceOK(t, e)
	sourceOK(t, r.SetGoalEditor(ctx, goal.ID, "first"))
	_, e = r.UpdateGoal(ctx, goal.ID, GoalPatch{Title: ptr("changed"), UpdatedBy: ptr("task-editor")})
	sourceOK(t, e)
	edit, e := r.PromptEdit(ctx, PromptTask, task.ID)
	sourceOK(t, e)
	sourceEq(t, edit.UserID, "task-editor")
	goals, e := r.ListGoalsForTask(ctx, task.ID)
	sourceOK(t, e)
	sourceEq(t, len(goals), 1)
	g.TaskID = nil
	pg, e := r.CreateGoalBy(ctx, g, ptr("project-editor"))
	sourceOK(t, e)
	edit, e = r.PromptEdit(ctx, PromptProject, p.ID)
	sourceOK(t, e)
	sourceEq(t, edit.UserID, "project-editor")
	goals, e = r.ListGoalsForProject(ctx, p.ID)
	sourceOK(t, e)
	sourceEq(t, len(goals), 1)
	g.ProjectID = nil
	g.Kind = "standing"
	standing, e := r.CreateGoal(ctx, g)
	sourceOK(t, e)
	_, e = r.UpdateGoal(ctx, standing.ID, GoalPatch{UpdatedBy: ptr("swarm-editor")})
	sourceOK(t, e)
	edit, e = r.PromptEdit(ctx, PromptSwarm, s.ID)
	sourceOK(t, e)
	sourceEq(t, edit.UserID, "swarm-editor")
	goals, e = r.ListStandingGoals(ctx, s.ID)
	sourceOK(t, e)
	sourceEq(t, len(goals), 1)
	sourceOK(t, r.DeleteGoal(ctx, pg.ID))
	sourceOK(t, r.DeleteTask(ctx, task.ID))
	if _, e = r.GetGoal(ctx, goal.ID); e == nil {
		t.Fatal("task goal survived")
	}
	m, e := r.CreateMessage(ctx, NewMessage{SwarmID: s.ID, WorkspaceID: "ws", ProjectID: &p.ID, ToAgentID: &a.ID, Kind: "note", Body: "private", Meta: json.RawMessage(`null`)})
	sourceOK(t, e)
	m, e = r.GetMessage(ctx, m.ID)
	sourceOK(t, e)
	sourceEq(t, m.Body, "private")
	board, e := r.ListBoard(ctx, s.ID, &p.ID, nil, 10)
	sourceOK(t, e)
	sourceEq(t, len(board), 1)
	board, e = r.BoardForAgent(ctx, s.ID, "other", 10)
	sourceOK(t, e)
	sourceEq(t, len(board), 0)
	runInput := runInput(s.ID, a.ID, &child.ID)
	runInput.ProjectID = &p.ID
	runInput.Kind = "verify"
	v, e := r.CreateRun(ctx, runInput)
	sourceOK(t, e)
	sourceOK(t, r.StopVerificationRuns(ctx, child.ID))
	status, e := r.RunStatus(ctx, v.ID)
	sourceOK(t, e)
	sourceEq(t, status, ptr("stopped"))
	runInput.Kind = "task"
	v, e = r.CreateRun(ctx, runInput)
	sourceOK(t, e)
	ids, e := r.StopActiveRunsForProject(ctx, p.ID)
	sourceOK(t, e)
	sourceEq(t, ids, []string{v.ID})
	sourceOK(t, r.DeleteProject(ctx, p.ID))
	if _, e = r.GetProject(ctx, p.ID); e == nil {
		t.Fatal("project survived")
	}
	if _, e = r.GetRun(ctx, v.ID); e != nil {
		t.Fatal("source retains history", e)
	}
	tr, e := r.CreateTrigger(ctx, NewTrigger{SwarmID: s.ID, WorkspaceID: "ws", Channel: "slack", Enabled: true})
	sourceOK(t, e)
	_, e = r.GetTrigger(ctx, tr.ID)
	sourceOK(t, e)
	triggers, e := r.ListTriggers(ctx, s.ID)
	sourceOK(t, e)
	sourceEq(t, len(triggers), 1)
	sourceOK(t, r.DeleteTrigger(ctx, tr.ID))
	sourceOK(t, r.DeleteAgent(ctx, a.ID))
	sourceOK(t, r.DeleteSwarm(ctx, s.ID))
	if _, e = r.GetSwarm(ctx, s.ID); e == nil {
		t.Fatal("swarm survived")
	}
	if _, e = r.GetRun(ctx, v.ID); e == nil {
		t.Fatal("run survived cascade")
	}
	exists, e := r.UserExists(ctx, "missing")
	sourceOK(t, e)
	sourceEq(t, exists, false)
}
func TestGoalAtomicProvenanceRollsBackOnFailure(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	task := sourceTask(t, r, "s", "todo")
	_, e := r.exec(ctx, "fixture", `CREATE TRIGGER private_refuse_editor BEFORE UPDATE OF prompt_updated_by ON swarm_tasks BEGIN SELECT RAISE(ABORT,'private editor failure');END`)
	sourceOK(t, e)
	g := goalInput("s")
	g.TaskID = &task.ID
	if _, e = r.CreateGoalBy(ctx, g, ptr("editor")); e == nil {
		t.Fatal("expected failure")
	}
	goals, e := r.ListGoalsForTask(ctx, task.ID)
	sourceOK(t, e)
	sourceEq(t, len(goals), 0)
	who, e := r.TaskPromptEditor(ctx, task.ID)
	sourceOK(t, e)
	sourceEq(t, who, (*string)(nil))
}
