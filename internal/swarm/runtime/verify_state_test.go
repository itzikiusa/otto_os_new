package runtime

import (
	"context"
	"encoding/json"
	"otto/internal/swarmrepo"
	"testing"
)

func verifyTaskFixture(t *testing.T, o HostOptions) (swarmrepo.SwarmTask, string) {
	t.Helper()
	ctx := context.Background()
	r := metaRequest(t, o)
	p, e := o.Repository.CreateProject(ctx, swarmrepo.NewProject{SwarmID: r.SwarmID, WorkspaceID: r.Workspace.ID, Name: "p", CreatedBy: r.User.ID})
	if e != nil {
		t.Fatal(e)
	}
	task, e := o.Repository.CreateTask(ctx, swarmrepo.NewTask{ProjectID: p.ID, SwarmID: r.SwarmID, WorkspaceID: r.Workspace.ID, Title: "private", CreatedBy: r.User.ID, Labels: json.RawMessage(`[]`), DependsOn: json.RawMessage(`[]`)})
	if e != nil {
		t.Fatal(e)
	}
	return task, r.AgentID
}
func TestConcreteGoalAssemblyRetainsTemplateAuthorOrderingAndCopiesOnce(t *testing.T) {
	o, _ := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	task, _ := verifyTaskFixture(t, o)
	goal := func(title, kind string, project, taskID *string, order int64) swarmrepo.SwarmGoal {
		v, e := o.Repository.CreateGoal(ctx, swarmrepo.NewGoal{SwarmID: task.SwarmID, WorkspaceID: task.WorkspaceID, ProjectID: project, TaskID: taskID, Title: title, Kind: kind, CreatedBy: "source-template-author", OrderIdx: order, MaxRetries: 7, Blocking: true})
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	explicit := goal("NO CODE DUPLICATION", "explicit", &task.ProjectID, &task.ID, 100)
	template := goal("project requirement", "project", &task.ProjectID, nil, -2)
	if !h.TaskHasGoals(ctx, task) {
		t.Fatal("actual goals invisible")
	}
	all := h.AssembleTaskGoals(ctx, task)
	if len(all) != 5 || all[0].ID != explicit.ID {
		t.Fatal(all)
	}
	var copied *swarmrepo.SwarmGoal
	for i := range all {
		if all[i].Title == template.Title {
			copied = &all[i]
		}
	}
	if copied == nil || copied.CreatedBy != template.CreatedBy || copied.ID == template.ID || copied.TaskID == nil || *copied.TaskID != task.ID || copied.OrderIdx != 998 || copied.MaxRetries != 7 {
		t.Fatal(copied)
	}
	again := h.AssembleTaskGoals(ctx, task)
	if len(again) != len(all) {
		t.Fatal("goal copy not idempotent", len(again), len(all))
	}
	for i := range again {
		if again[i].ID != all[i].ID {
			t.Fatal("copied goal replaced", all, again)
		}
	}
	standing, e := o.Repository.ListStandingGoals(ctx, task.SwarmID)
	if e != nil || len(standing) != 4 {
		t.Fatal(standing, e)
	}
}
func TestConcreteLeaderResolutionPrefersActualManagerThenRootOrSelf(t *testing.T) {
	o, _ := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	task, dev := verifyTaskFixture(t, o)
	manager, e := o.Repository.CreateAgent(ctx, swarmrepo.NewAgent{SwarmID: task.SwarmID, WorkspaceID: task.WorkspaceID, Name: "lead", Title: "Lead", CreatedBy: task.CreatedBy, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Repository.UpdateAgent(ctx, dev, swarmrepo.AgentPatch{ReportsTo: nullablePointer(&manager.ID)}); e != nil {
		t.Fatal(e)
	}
	if v := h.ResolveLeader(ctx, task.SwarmID, dev); v == nil || v.ID != manager.ID {
		t.Fatal(v)
	}
	if v := h.ResolveLeader(ctx, task.SwarmID, manager.ID); v == nil || v.ID != manager.ID {
		t.Fatal("root cannot self verify", v)
	}
	if v := h.ResolveLeader(ctx, "missing", "missing"); v != nil {
		t.Fatal(v)
	}
}
func TestConcreteStopVerificationSettlesOnlyVerifyingTaskAndActiveVerifyRuns(t *testing.T) {
	o, _ := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	task, dev := verifyTaskFixture(t, o)
	if _, e = o.Repository.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("verifying")}); e != nil {
		t.Fatal(e)
	}
	handle, ok := o.Control.AdmitVerification(task.ID, dev, task.SwarmID)
	if !ok {
		t.Fatal("admit")
	}
	defer handle.Close()
	runs := []swarmrepo.SwarmRun{}
	for _, kind := range []string{"verify", "fix", "task"} {
		r, e := o.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: task.WorkspaceID, SwarmID: task.SwarmID, AgentID: dev, TaskID: &task.ID, Kind: kind, Trigger: "manual"})
		if e != nil {
			t.Fatal(e)
		}
		runs = append(runs, r)
	}
	h.StopTaskVerification(ctx, task.ID)
	row, e := o.Repository.GetTask(ctx, task.ID)
	if e != nil || row.Status != "blocked" || !handle.Cancel.Cancelled() || o.Control.IsVerifying(task.ID) {
		t.Fatal(row, e)
	}
	for i, run := range runs {
		r, e := o.Repository.GetRun(ctx, run.ID)
		want := "stopped"
		if i == 2 {
			want = "queued"
		}
		if e != nil || r.Status != want {
			t.Fatal(r, e)
		}
	}
	messages, e := o.Repository.ListBoard(ctx, task.SwarmID, nil, nil, 100)
	if e != nil || len(messages) != 1 || messages[0].Kind != "status" {
		t.Fatal(messages, e)
	}
	h.StopTaskVerification(ctx, task.ID)
	messages, e = o.Repository.ListBoard(ctx, task.SwarmID, nil, nil, 100)
	if e != nil || len(messages) != 1 {
		t.Fatal("repeat stop posted false transition", messages, e)
	}
}
