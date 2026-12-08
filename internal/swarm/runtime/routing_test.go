package runtime

import (
	"context"
	"encoding/json"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

type routeWorld struct {
	h            *Host
	task         swarmrepo.SwarmTask
	dev, manager swarmrepo.SwarmAgent
}

func routingWorld(t *testing.T) routeWorld {
	t.Helper()
	o, _ := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(h.Close)
	task, devID := verifyTaskFixture(t, o)
	manager, e := o.Repository.CreateAgent(ctx, swarmrepo.NewAgent{SwarmID: task.SwarmID, WorkspaceID: task.WorkspaceID, Name: "Lead", Title: "Engineering Lead", Provider: "claude", CreatedBy: task.CreatedBy})
	if e != nil {
		t.Fatal(e)
	}
	dev, e := o.Repository.UpdateAgent(ctx, devID, swarmrepo.AgentPatch{Title: valuePointer("Developer"), ReportsTo: nullablePointer(&manager.ID)})
	if e != nil {
		t.Fatal(e)
	}
	task, e = o.Repository.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("in_progress"), AssigneeAgentID: nullablePointer(&dev.ID)})
	if e != nil {
		t.Fatal(e)
	}
	if e = o.Repository.SetSwarmStatus(ctx, task.SwarmID, "active"); e != nil {
		t.Fatal(e)
	}
	return routeWorld{h, task, dev, manager}
}
func (w routeWorld) run(t *testing.T, kind string) swarmrepo.SwarmRun {
	t.Helper()
	r, e := w.h.options.Repository.CreateRun(context.Background(), swarmrepo.NewRun{WorkspaceID: w.task.WorkspaceID, SwarmID: w.task.SwarmID, ProjectID: &w.task.ProjectID, TaskID: &w.task.ID, AgentID: w.dev.ID, Kind: kind, Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func (w routeWorld) current(t *testing.T) swarmrepo.SwarmTask {
	t.Helper()
	r, e := w.h.options.Repository.GetTask(context.Background(), w.task.ID)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func (w routeWorld) posts(t *testing.T, kind string) []swarmrepo.SwarmMessage {
	t.Helper()
	all, e := w.h.options.Repository.ListBoard(context.Background(), w.task.SwarmID, nil, &w.task.ID, 100)
	if e != nil {
		t.Fatal(e)
	}
	out := []swarmrepo.SwarmMessage{}
	for _, m := range all {
		if m.Kind == kind {
			out = append(out, m)
		}
	}
	return out
}
func TestSourceRoutingOperatorChangesWinAndDeletedTaskDoesNothing(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	run := w.run(t, "task")
	if _, e := w.h.options.Repository.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("cancelled")}); e != nil {
		t.Fatal(e)
	}
	w.h.RouteResultInner(ctx, run, w.task, &swarm.SwarmTurnResult{Status: "done", Summary: "all good"})
	if got := w.current(t); got.Status != "cancelled" {
		t.Fatal(got)
	}
	posts := w.posts(t, "status")
	if len(posts) != 1 || !strings.Contains(posts[0].Body, "left as you set it") {
		t.Fatal(posts)
	}
	if e := w.h.options.Repository.DeleteTask(ctx, w.task.ID); e != nil {
		t.Fatal(e)
	}
	w.h.RouteResultInner(ctx, run, w.task, &swarm.SwarmTurnResult{Status: "done", Handoffs: []swarm.TurnHandoff{{ToRole: "Lead", Brief: "must not repopulate"}}})
	tasks, e := w.h.options.Repository.ListTasks(ctx, w.task.ProjectID)
	if e != nil || len(tasks) != 0 {
		t.Fatal(tasks, e)
	}
}
func TestSourceRoutingPausedStopRefundsButOperatorStopBlocks(t *testing.T) {
	for _, reason := range []string{"paused", "stopped by operator"} {
		t.Run(reason, func(t *testing.T) {
			w := routingWorld(t)
			ctx := context.Background()
			if _, e := w.h.options.Repository.BumpTaskAttempt(ctx, w.task.ID); e != nil {
				t.Fatal(e)
			}
			run := w.run(t, "task")
			if _, e := w.h.options.Repository.StopActiveRunsWithReason(ctx, w.task.SwarmID, reason); e != nil {
				t.Fatal(e)
			}
			w.h.RouteResultInner(ctx, run, w.task, nil)
			got := w.current(t)
			want, attempts := "blocked", int64(1)
			if reason == "paused" {
				want, attempts = "todo", 0
			}
			if got.Status != want || got.Attempts != attempts {
				t.Fatal(got)
			}
		})
	}
}
func TestSourceRoutingFailedTurnRetriesThenStopsAtAttemptCeiling(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	run := w.run(t, "task")
	w.h.RouteResultInner(ctx, run, w.task, nil)
	if row := w.current(t); row.Status != "todo" {
		t.Fatal(row)
	}
	for i := 0; i < 3; i++ {
		if _, e := w.h.options.Repository.BumpTaskAttempt(ctx, w.task.ID); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := w.h.options.Repository.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("in_progress")}); e != nil {
		t.Fatal(e)
	}
	w.h.RouteResultInner(ctx, run, w.task, nil)
	if row := w.current(t); row.Status != "blocked" {
		t.Fatal(row)
	}
	if len(w.posts(t, "escalation")) != 1 {
		t.Fatal(w.posts(t, "escalation"))
	}
}
func TestSourceRoutingManagedICProposalBecomesOneManagerTriage(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	run := w.run(t, "task")
	w.h.RouteResultInner(ctx, run, w.task, &swarm.SwarmTurnResult{Status: "done", Subtasks: []swarm.TurnSubtask{{Title: "one", Description: "first"}, {Title: "two", Description: "second"}}})
	tasks, e := w.h.options.Repository.ListTasks(ctx, w.task.ProjectID)
	if e != nil || len(tasks) != 2 {
		t.Fatal(tasks, e)
	}
	for _, task := range tasks {
		if task.ID == w.task.ID {
			continue
		}
		if task.AssigneeAgentID == nil || *task.AssigneeAgentID != w.manager.ID || !strings.Contains(task.Description, "- one: first") || !strings.Contains(task.Description, "- two: second") {
			t.Fatal(task)
		}
		var labels []string
		_ = json.Unmarshal(task.Labels, &labels)
		if len(labels) != 3 || labels[0] != "proposal" || labels[1] != "hops:1" || labels[2] != "source-run:"+run.ID {
			t.Fatal(labels)
		}
	}
}
func TestSourceRoutingHandoffHopCapAndReplayDedup(t *testing.T) {
	t.Run("cap", func(t *testing.T) {
		w := routingWorld(t)
		ctx := context.Background()
		labels := json.RawMessage(`["hops:3"]`)
		task, e := w.h.options.Repository.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Labels: &labels})
		if e != nil {
			t.Fatal(e)
		}
		run := w.run(t, "task")
		w.h.RouteResultInner(ctx, run, task, &swarm.SwarmTurnResult{Status: "done", Handoffs: []swarm.TurnHandoff{{ToRole: "Lead", Brief: "another task"}}})
		tasks, e := w.h.options.Repository.ListTasks(ctx, task.ProjectID)
		if e != nil || len(tasks) != 1 || len(w.posts(t, "escalation")) != 1 {
			t.Fatal(tasks, e)
		}
	})
	t.Run("same source run", func(t *testing.T) {
		w := routingWorld(t)
		ctx := context.Background()
		run := w.run(t, "task")
		result := &swarm.SwarmTurnResult{Status: "in_progress", Handoffs: []swarm.TurnHandoff{{ToRole: "Lead", Brief: "same proposal"}}}
		w.h.RouteResultInner(ctx, run, w.task, result)
		if _, e := w.h.options.Repository.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("in_progress")}); e != nil {
			t.Fatal(e)
		}
		secondRun := w.run(t, "task")
		w.h.RouteResultInner(ctx, secondRun, w.task, result)
		tasks, e := w.h.options.Repository.ListTasks(ctx, w.task.ProjectID)
		if e != nil || len(tasks) != 2 {
			t.Fatal(tasks, e)
		}
	})
}

func TestSourceRoutingPlanningDedupsFinishedChildrenAndCapsOpenBoard(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	run := w.run(t, "planning")
	result := &swarm.SwarmTurnResult{Status: "done", Subtasks: []swarm.TurnSubtask{{Title: "Keep original", Description: "real plan", AssigneeRole: valuePointer("Developer")}, {Title: " keep ORIGINAL ", Description: "duplicate"}}}
	w.h.RouteResultInner(ctx, run, w.task, result)
	tasks, e := w.h.options.Repository.ListTasks(ctx, w.task.ProjectID)
	if e != nil || len(tasks) != 2 {
		t.Fatal(tasks, e)
	}
	for _, task := range tasks {
		if task.ID != w.task.ID {
			if _, e = w.h.options.Repository.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("done")}); e != nil {
				t.Fatal(e)
			}
		}
	}
	w.h.RouteResultInner(ctx, run, w.task, result)
	tasks, e = w.h.options.Repository.ListTasks(ctx, w.task.ProjectID)
	if e != nil || len(tasks) != 2 {
		t.Fatal("completed delegated child duplicated", tasks, e)
	}
	for i := len(tasks); i < maxOpenAgentTasks+1; i++ {
		_, e = w.h.options.Repository.CreateTask(ctx, swarmrepo.NewTask{ProjectID: w.task.ProjectID, SwarmID: w.task.SwarmID, WorkspaceID: w.task.WorkspaceID, Title: "open-" + string(rune('A'+i)), Status: "todo", CreatedBy: w.task.CreatedBy, Labels: json.RawMessage(`[]`), DependsOn: json.RawMessage(`[]`)})
		if e != nil {
			t.Fatal(e)
		}
	}
	before, e := w.h.options.Repository.ListTasks(ctx, w.task.ProjectID)
	if e != nil {
		t.Fatal(e)
	}
	w.h.RouteResultInner(ctx, run, w.task, &swarm.SwarmTurnResult{Status: "done", Subtasks: []swarm.TurnSubtask{{Title: "beyond cap"}}})
	after, e := w.h.options.Repository.ListTasks(ctx, w.task.ProjectID)
	if e != nil || len(after) != len(before) {
		t.Fatal("open board cap exceeded", len(before), len(after), e)
	}
	if len(w.posts(t, "escalation")) != 1 {
		t.Fatal(w.posts(t, "escalation"))
	}
}
func TestSourceRoutingCheckpointAndReviewOriginAreIdempotent(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	run := w.run(t, "task")
	result := &swarm.SwarmTurnResult{Status: "done", Summary: "review me", Reviews: []swarm.TurnReview{{ReviewerRole: "Engineering Lead", Of: "private-artifact"}}}
	raw, _ := json.Marshal(result)
	if _, e := w.h.options.Repository.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Status: valuePointer("done"), Result: nullablePointer(valuePointer(json.RawMessage(raw)))}); e != nil {
		t.Fatal(e)
	}
	w.h.RouteResult(ctx, run, w.task, result)
	if current := w.current(t); current.Status != "in_review" {
		t.Fatal(current)
	}
	tasks, e := w.h.options.Repository.ListTasks(ctx, w.task.ProjectID)
	if e != nil || len(tasks) != 2 {
		t.Fatal(tasks, e)
	}
	var reviewID string
	for _, task := range tasks {
		if task.ID != w.task.ID {
			reviewID = task.ID
			if !hasLabel(task.Labels, "review-source:"+run.ID+":0") {
				t.Fatal(task)
			}
		}
	}
	w.h.RouteResult(ctx, run, w.task, result)
	tasks, e = w.h.options.Repository.ListTasks(ctx, w.task.ProjectID)
	if e != nil || len(tasks) != 2 {
		t.Fatal("checkpoint replay duplicated review", tasks, e)
	}
	h := w.h
	h.RecoverCompletedResults(ctx, w.task.SwarmID)
	tasks, e = h.options.Repository.ListTasks(ctx, w.task.ProjectID)
	if e != nil || len(tasks) != 2 {
		t.Fatal("recovery duplicated routed review", tasks, e)
	}
	if _, e = h.options.Repository.GetTask(ctx, reviewID); e != nil {
		t.Fatal(e)
	}
}
