package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

func TestWorkflowSwarmTaskActualPersistedQueueAndSourceProjectAuthority(t *testing.T) {
	s, store, _, _ := workflowService(t)
	repo := swarmrepo.New(store.db)
	s.o.Swarm = repo
	ctx := context.Background()
	ws, e := s.o.Workspaces.Create(ctx, "Project workspace", t.TempDir(), "u")
	if e != nil {
		t.Fatal(e)
	}
	swarm, e := repo.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: ws.ID, Name: "Private", Config: json.RawMessage(`{}`), CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	project, e := repo.CreateProject(ctx, swarmrepo.NewProject{SwarmID: swarm.ID, WorkspaceID: ws.ID, Name: "Private project", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	params, _ := json.Marshal(map[string]any{"swarm_id": swarm.ID, "project_id": project.ID, "title": "Ticket {ticket}: {ok}", "description": "Input {n} / {obj}"})
	wf, e := store.Create(ctx, "w", "Swarm task", "", "", Graph{Nodes: []Node{{ID: "task", Kind: "swarm_task", Params: params}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{"ticket":"ABC-7","ok":false,"n":18446744073709551615,"obj":{"x":1}}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, run.ID)
	awaitOwnedExit(t, s, run.ID)
	if got.Status != RunSuccess {
		t.Fatal(got)
	}
	var id string
	json.Unmarshal(bindingFields(got.Nodes[0].Output)["task_id"], &id)
	task, e := repo.GetTask(ctx, id)
	if e != nil || task.WorkspaceID != ws.ID || task.ProjectID != project.ID || task.SwarmID != swarm.ID || task.Status != "todo" || task.Priority != "medium" || task.CreatedBy != "workflow-engine" || task.Title != "Ticket ABC-7: false" || task.Description != `Input 18446744073709551615 / {"x":1}` || task.AssigneeAgentID != nil || task.ParentTaskID != nil || task.OrderIdx != 0 || string(task.DependsOn) != "[]" || string(task.Labels) != "[]" {
		t.Fatal(task, e)
	}
	params, _ = json.Marshal(map[string]any{"swarm_id": "wrong", "project_id": project.ID})
	_, _, e = s.executeSwarmTask(ctx, Node{Params: params}, nil)
	if e == nil || !strings.Contains(e.Error(), "project not in given swarm") {
		t.Fatal(e)
	}
	for _, raw := range []string{`{}`, `{"swarm_id":"s"}`, `{"swarm_id":"s","project_id":"missing"}`} {
		_, _, e = s.executeSwarmTask(ctx, Node{Params: json.RawMessage(raw)}, nil)
		if e == nil {
			t.Fatal(raw)
		}
	}
	tasks, e := repo.ListTasks(ctx, project.ID)
	if e != nil || len(tasks) != 1 {
		t.Fatal(tasks, e)
	}
}
func TestWorkflowSwarmSelectedStoreFence(t *testing.T) {
	s, _, _, _ := workflowService(t)
	_, foreign, _, _ := workflowService(t)
	opts := s.o
	opts.Swarm = swarmrepo.New(foreign.db)
	if child, e := NewService(opts); e == nil {
		child.Close()
		t.Fatal("foreign swarm queue accepted")
	}
}
