package swarmrepo

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"testing"
)

func runInput(swarm, agent string, task *string) NewRun {
	return NewRun{SwarmID: swarm, WorkspaceID: "ws", AgentID: agent, TaskID: task, Kind: "task", Trigger: "manual"}
}

// Source budget_run_queries_and_attempt_numbering, update_run_if_status_is_a_compare_and_set,
// busy_agents_and_task_status_counts; reservation_serializes_competing_producers_and_stop.
func TestSourceRunBudgetsAttemptsGuardedUpdateAndReservation(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	s, e := r.CreateSwarm(ctx, swarmInput())
	if e != nil {
		t.Fatal(e)
	}
	if e = r.SetSwarmStatus(ctx, s.ID, "active"); e != nil {
		t.Fatal(e)
	}
	task, e := r.CreateTask(ctx, taskInput(s.ID, "todo"))
	if e != nil {
		t.Fatal(e)
	}
	input := runInput(s.ID, "a", &task.ID)
	a, e := r.ReserveRun(ctx, input, false)
	if e != nil || a.Status != "queued" || a.Attempt != 0 {
		t.Fatal(a, e)
	}
	_, e = r.ReserveRun(ctx, input, false)
	var p core.Error
	if !errors.As(e, &p) || p.Kind != core.Conflict {
		t.Fatal(e)
	}
	busy, e := r.BusyAgents(ctx, s.ID)
	if e != nil || len(busy) != 1 {
		t.Fatal(busy, e)
	}
	n, e := r.ActiveRunCount(ctx, s.ID)
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	n, e = r.RunningCount(ctx, s.ID)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
	changed, e := r.UpdateRunIfStatus(ctx, a.ID, []string{"queued"}, RunPatch{Status: ptr("stopped")})
	if e != nil || changed == nil {
		t.Fatal(changed, e)
	}
	changed, e = r.UpdateRunIfStatus(ctx, a.ID, []string{"queued"}, RunPatch{Status: ptr("done")})
	if e != nil || changed != nil {
		t.Fatal(changed, e)
	}
	b, e := r.CreateRun(ctx, input)
	if e != nil || b.Attempt != 1 {
		t.Fatal(b, e)
	}
	cost := 1.25
	raw := json.RawMessage(`{"status":"done"}`)
	b, e = r.UpdateRun(ctx, b.ID, RunPatch{Status: ptr("done"), CostUSD: ptr(&cost), Result: ptr(&raw), SessionID: ptr(ptr("session"))})
	if e != nil {
		t.Fatal(e)
	}
	spend, e := r.SwarmSpend(ctx, s.ID)
	if e != nil || spend.TotalRuns != 2 || spend.CostUSD != 1.25 {
		t.Fatal(spend, e)
	}
	lite, e := r.ListRunsLite(ctx, RunFilter{SwarmID: &s.ID})
	if e != nil || len(lite) != 2 {
		t.Fatal(lite, e)
	}
	for _, v := range lite {
		if v.Result != nil {
			t.Fatal(v)
		}
	}
	sessions, e := r.LatestTaskSessions(ctx, s.ID)
	if e != nil || sessions[task.ID] != "session" {
		t.Fatal(sessions, e)
	}
}
