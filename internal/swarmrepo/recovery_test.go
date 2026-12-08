package swarmrepo

import (
	"context"
	"encoding/json"
	"testing"
)

// Source fail_running_preserves_success_waiting_for_routing, fail_running_refunds_interrupted_attempt,
// unstarted_scheduled_occurrence_rewinds_only_its_cursor.
func TestSourceRecoveryAndScheduledCursor(t *testing.T) {
	r := New(privateStore(t))
	ctx := context.Background()
	s, e := r.CreateSwarm(ctx, swarmInput())
	if e != nil {
		t.Fatal(e)
	}
	if e = r.SetSwarmStatus(ctx, s.ID, "active"); e != nil {
		t.Fatal(e)
	}
	task, e := r.CreateTask(ctx, taskInput(s.ID, "in_progress"))
	if e != nil {
		t.Fatal(e)
	}
	run, e := r.CreateRun(ctx, runInput(s.ID, "a", &task.ID))
	if e != nil {
		t.Fatal(e)
	}
	raw := json.RawMessage(`{"status":"done","summary":"already implemented"}`)
	_, e = r.UpdateRun(ctx, run.ID, RunPatch{Status: ptr("done"), Result: ptr(&raw)})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.FailRunning(ctx, "restart"); e != nil {
		t.Fatal(e)
	}
	got, e := r.GetTask(ctx, task.ID)
	if e != nil || got.Status != "in_progress" {
		t.Fatal(got, e)
	}
	ready, e := r.ReadyTasks(ctx, s.ID)
	if e != nil || len(ready) != 0 {
		t.Fatal(ready, e)
	}
	pending, e := r.PendingTaskResults(ctx, s.ID)
	if e != nil || len(pending) != 1 {
		t.Fatal(pending, e)
	}
	if e = r.FinishTaskRouting(ctx, run.ID); e != nil {
		t.Fatal(e)
	}
	pending, e = r.PendingTaskResults(ctx, s.ID)
	if e != nil || len(pending) != 0 {
		t.Fatal(pending, e)
	}
	schedule := json.RawMessage(`{"cadence":"once","enabled":true}`)
	agent, e := r.CreateAgent(ctx, agentInput(s.ID, &schedule))
	if e != nil {
		t.Fatal(e)
	}
	n := runInput(s.ID, agent.ID, nil)
	n.Kind = "scheduled"
	n.Trigger = "scheduled"
	reserved, e := r.ReserveScheduledRun(ctx, n, *agent.Schedule, "fired")
	if e != nil || reserved == nil {
		t.Fatal(reserved, e)
	}
	stopped, e := r.ReleaseUnstartedScheduledOccurrence(ctx, reserved.ID, agent.ID, "fired", nil)
	if e != nil || !stopped {
		t.Fatal(stopped, e)
	}
	agent, e = r.GetAgent(ctx, agent.ID)
	if e != nil {
		t.Fatal(e)
	}
	var value map[string]any
	if e = json.Unmarshal(*agent.Schedule, &value); e != nil {
		t.Fatal(e)
	}
	if _, exists := value["last_run"]; exists {
		t.Fatal(value)
	}
	count, e := r.TotalRunCount(ctx, s.ID)
	if e != nil || count != 1 {
		t.Fatal(count, e)
	}
}
func TestScheduledChangedReturnsNoneWithoutAdvancing(t *testing.T) {
	r := New(privateStore(t))
	ctx := context.Background()
	s, e := r.CreateSwarm(ctx, swarmInput())
	if e != nil {
		t.Fatal(e)
	}
	if e = r.SetSwarmStatus(ctx, s.ID, "active"); e != nil {
		t.Fatal(e)
	}
	schedule := json.RawMessage(`{"enabled":true}`)
	agent, e := r.CreateAgent(ctx, agentInput(s.ID, &schedule))
	if e != nil {
		t.Fatal(e)
	}
	got, e := r.ReserveScheduledRun(ctx, runInput(s.ID, agent.ID, nil), json.RawMessage(`{"enabled":false}`), "fired")
	if e != nil || got != nil {
		t.Fatal(got, e)
	}
}
