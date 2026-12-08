//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/gitservice"
	"otto/internal/swarmrepo"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"testing"
)

func TestIntegratedWorkflowSwarmTaskUsesActualSharedQueueWithoutLaunch(t *testing.T) {
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "workflow-swarm-mounted-root", true)
	ctx := context.Background()
	repo := f.app.swarmRepo
	if repo == nil || !repo.UsesStore(f.store) {
		t.Fatal("actual selected Swarm repository absent")
	}
	current, e := workspaces.New(f.store).Create(ctx, "Workflow owner", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	projectWS, e := workspaces.New(f.store).Create(ctx, "Swarm project workspace", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	// Source derives the task's workspace from the actual project; it does not
	// impose a new restriction tying it to the Workflow's workspace.
	swarm, e := repo.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: projectWS.ID, Name: "Private mounted swarm", Config: json.RawMessage(`{}`), CreatedBy: owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	project, e := repo.CreateProject(ctx, swarmrepo.NewProject{SwarmID: swarm.ID, WorkspaceID: projectWS.ID, Name: "Private mounted project", CreatedBy: owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	// This registered private directory preflights without invoking Git.
	if _, e = gitservice.NewStore(f.store).CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: current.ID, Name: "Private registered", Path: current.RootPath}); e != nil {
		t.Fatal(e)
	}
	var beforeSessions int
	if e = f.store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&beforeSessions); e != nil {
		t.Fatal(e)
	}
	beforeLive := f.app.sessions.LiveCount()
	graph := map[string]any{"nodes": []any{map[string]any{"id": "queue", "kind": "swarm_task", "params": map[string]any{"swarm_id": swarm.ID, "project_id": project.ID, "title": "Ticket {ticket}: {ok}", "description": "Input {n} / {obj}"}}}, "edges": []any{}}
	raw, e := json.Marshal(map[string]any{"name": "Actual Swarm queue", "graph": graph})
	if e != nil {
		t.Fatal(e)
	}
	wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+current.ID+"/workflows", string(raw), token, nil))
	run := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+wf.ID+"/run", `{"input":{"ticket":"ABC-7","ok":false,"n":18446744073709551615,"obj":{"x":1}}}`, token, nil))
	got := mountedWorkflowWait(t, f, run.ID, func(r workflows.WorkflowRun) bool { return r.Status == workflows.RunSuccess })
	if len(got.Nodes) != 1 || got.Nodes[0].Status != workflows.NodeSuccess {
		t.Fatal(got)
	}
	var output struct{ TaskID, Title, Status string }
	var fields map[string]json.RawMessage
	if e = json.Unmarshal(got.Nodes[0].Output, &fields); e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(fields["task_id"], &output.TaskID); e != nil {
		t.Fatal(e)
	}
	json.Unmarshal(fields["title"], &output.Title)
	json.Unmarshal(fields["status"], &output.Status)
	task, e := repo.GetTask(ctx, output.TaskID)
	if e != nil || task.WorkspaceID != projectWS.ID || task.ProjectID != project.ID || task.SwarmID != swarm.ID || task.Title != "Ticket ABC-7: false" || task.Description != `Input 18446744073709551615 / {"x":1}` || task.Status != "todo" || task.Priority != "medium" || task.CreatedBy != "workflow-engine" || task.AssigneeAgentID != nil || task.ParentTaskID != nil || task.ResultRef != nil || task.OrderIdx != 0 || string(task.DependsOn) != "[]" || string(task.Labels) != "[]" || output.Title != task.Title || output.Status != task.Status {
		t.Fatal(task, output, e)
	}
	tasks, e := repo.ListTasks(ctx, project.ID)
	if e != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatal(tasks, e)
	}
	runs, e := repo.ListRuns(ctx, swarmrepo.RunFilter{})
	if e != nil || len(runs) != 0 {
		t.Fatal("queue insertion automatically launched a Swarm run", runs, e)
	}
	agents, e := repo.ListAgents(ctx, swarm.ID)
	if e != nil || len(agents) != 0 {
		t.Fatal("queue insertion fabricated an agent", agents, e)
	}
	after, e := repo.GetSwarm(ctx, swarm.ID)
	if e != nil || after.Status != "paused" || after.RunStartedAt != nil {
		t.Fatal("queue insertion activated Swarm", after, e)
	}
	var afterSessions int
	if e = f.store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&afterSessions); e != nil {
		t.Fatal(e)
	}
	if afterSessions != beforeSessions || f.app.sessions.LiveCount() != beforeLive {
		t.Fatal("queue insertion started sessions", beforeSessions, afterSessions, beforeLive, f.app.sessions.LiveCount())
	}
}
