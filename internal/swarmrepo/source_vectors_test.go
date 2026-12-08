package swarmrepo

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"otto/internal/core"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func sourceValue[T any](t *testing.T, v T, e error) T {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func sourceOK(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func sourceEq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v; want %#v", got, want)
	}
}
func activeSourceSwarm(t *testing.T, r *Repository) Swarm {
	t.Helper()
	s, e := r.CreateSwarm(context.Background(), swarmInput())
	sourceOK(t, e)
	sourceOK(t, r.SetSwarmStatus(context.Background(), s.ID, "active"))
	return s
}
func sourceTask(t *testing.T, r *Repository, s, status string) SwarmTask {
	t.Helper()
	v, e := r.CreateTask(context.Background(), taskInput(s, status))
	return sourceValue(t, v, e)
}
func sourceRun(t *testing.T, r *Repository, s, agent string, task *string) SwarmRun {
	t.Helper()
	v, e := r.CreateRun(context.Background(), runInput(s, agent, task))
	return sourceValue(t, v, e)
}
func scheduleObject(t *testing.T, raw *json.RawMessage) map[string]any {
	t.Helper()
	var v map[string]any
	if raw == nil {
		t.Fatal("missing schedule")
	}
	sourceOK(t, json.Unmarshal(*raw, &v))
	return v
}
func scheduledInput(s, a string) NewRun {
	v := runInput(s, a, nil)
	v.Kind = "scheduled"
	v.Trigger = "scheduled"
	return v
}

// Named subcases retain the original Rust test identity. These assert real DAO
// effects on a private migrated Store, never a synthetic runtime or SQL mock.
func TestSourceSwarmVectors(t *testing.T) {
	ctx := context.Background()
	t.Run("lite_runs_and_latest_task_sessions", func(t *testing.T) {
		r := New(privateStore(t))
		s := activeSourceSwarm(t, r)
		task := sourceTask(t, r, s.ID, "todo")
		raw := json.RawMessage(`{"summary":"big"}`)
		var runs []SwarmRun
		for i, kind := range []string{"task", "recruit", "task"} {
			input := runInput(s.ID, core.NewID(), &task.ID)
			input.ProjectID = &task.ProjectID
			input.Kind = kind
			v, e := r.CreateRun(ctx, input)
			sourceOK(t, e)
			p := RunPatch{Result: ptr(&raw)}
			if i == 0 {
				p.SessionID = ptr(ptr("sess-old"))
			}
			if i == 2 {
				p.SessionID = ptr(ptr("sess-new"))
			}
			v, e = r.UpdateRun(ctx, v.ID, p)
			sourceOK(t, e)
			runs = append(runs, v)
		}
		full, e := r.ListRuns(ctx, RunFilter{SwarmID: &s.ID})
		sourceOK(t, e)
		lite, e := r.ListRunsLite(ctx, RunFilter{SwarmID: &s.ID})
		sourceOK(t, e)
		var ids1, ids2 []string
		for _, v := range full {
			ids1 = append(ids1, v.ID)
			if v.Result == nil {
				t.Fatal(v)
			}
		}
		for _, v := range lite {
			ids2 = append(ids2, v.ID)
			sourceEq(t, v.Result != nil, v.Kind == "recruit")
		}
		sourceEq(t, ids1, ids2)
		sessions, e := r.LatestTaskSessions(ctx, s.ID)
		sourceOK(t, e)
		sourceEq(t, sessions[task.ID], "sess-new")
		sourceEq(t, len(sessions), 1)
	})
	t.Run("reservation_serializes_competing_producers_and_stop", func(t *testing.T) {
		r := New(privateStore(t))
		input := swarmInput()
		input.Config = json.RawMessage(`{"max_parallel_sessions":1}`)
		s, e := r.CreateSwarm(ctx, input)
		sourceOK(t, e)
		sourceOK(t, r.SetSwarmStatus(ctx, s.ID, "active"))
		var wg sync.WaitGroup
		results := make(chan error, 2)
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, e := r.ReserveRun(ctx, runInput(s.ID, "same-agent", nil), false)
				results <- e
			}()
		}
		wg.Wait()
		close(results)
		wins := 0
		for e := range results {
			if e == nil {
				wins++
			}
		}
		sourceEq(t, wins, 1)
		n, e := r.ActiveRunCount(ctx, s.ID)
		sourceOK(t, e)
		sourceEq(t, n, int64(1))
		sourceOK(t, r.SetSwarmStatus(ctx, s.ID, "paused"))
		_, e = r.StopActiveRuns(ctx, s.ID)
		sourceOK(t, e)
		_, e = r.ReserveRun(ctx, runInput(s.ID, "same-agent", nil), false)
		if e == nil {
			t.Fatal("paused admitted")
		}
		_, e = r.ReserveRun(ctx, runInput(s.ID, "same-agent", nil), true)
		sourceOK(t, e)
		sourceOK(t, r.SetSwarmStatus(ctx, s.ID, "aborted"))
		_, e = r.StopActiveRuns(ctx, s.ID)
		sourceOK(t, e)
		if _, e = r.ReserveRun(ctx, runInput(s.ID, "same-agent", nil), true); e == nil {
			t.Fatal("aborted admitted")
		}
	})
	t.Run("active_pause_reason_refuses_reserve_and_does_not_advance_schedule", func(t *testing.T) {
		r := New(privateStore(t))
		s := activeSourceSwarm(t, r)
		_, e := r.exec(ctx, "fixture", "UPDATE swarms SET pause_reason=? WHERE id=?", "cost budget reached", s.ID)
		sourceOK(t, e)
		for _, allow := range []bool{false, true} {
			if _, e = r.ReserveRun(ctx, runInput(s.ID, "a", nil), allow); e == nil {
				t.Fatal("reason admitted")
			}
		}
		raw := json.RawMessage(`{"cadence":"once","run_at":"2026-10-05T09:00:00+00:00","enabled":true}`)
		a, e := r.CreateAgent(ctx, agentInput(s.ID, &raw))
		sourceOK(t, e)
		_, e = r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), *a.Schedule, "2026-10-05T09:00:01+00:00")
		var conflict core.Error
		if !errors.As(e, &conflict) || conflict.Kind != core.Conflict {
			t.Fatal("scheduled admission must return Conflict", e)
		}
		a, e = r.GetAgent(ctx, a.ID)
		sourceOK(t, e)
		if _, ok := scheduleObject(t, a.Schedule)["last_run"]; ok {
			t.Fatal("advanced refused cursor")
		}
		n, e := r.ActiveRunCount(ctx, s.ID)
		sourceOK(t, e)
		sourceEq(t, n, int64(0))
		for _, pair := range [][2]string{{"paused", "cost budget reached"}, {"active", "   "}} {
			_, e = r.exec(ctx, "fixture", "UPDATE swarms SET status=?,pause_reason=? WHERE id=?", pair[0], pair[1], s.ID)
			sourceOK(t, e)
			if _, e = r.ReserveRun(ctx, runInput(s.ID, "a", nil), true); e == nil {
				t.Fatal(pair)
			}
		}
		_, e = r.exec(ctx, "fixture", "UPDATE swarms SET status='paused',pause_reason=NULL WHERE id=?", s.ID)
		sourceOK(t, e)
		if _, e = r.ReserveRun(ctx, runInput(s.ID, "a", nil), false); e == nil {
			t.Fatal("ordinary paused auto")
		}
		_, e = r.ReserveRun(ctx, runInput(s.ID, "a", nil), true)
		sourceOK(t, e)
	})
	t.Run("swarm_spend_sums_cost_and_counts_runs", func(t *testing.T) {
		r := New(privateStore(t))
		v, e := r.SwarmSpend(ctx, "s")
		sourceOK(t, e)
		sourceEq(t, v, SwarmSpend{})
		a := sourceRun(t, r, "s", "a", nil)
		b := sourceRun(t, r, "s", "b", nil)
		sourceRun(t, r, "s", "c", nil)
		for _, p := range []struct {
			id   string
			cost float64
		}{{a.ID, 1.25}, {b.ID, .75}} {
			_, e = r.UpdateRun(ctx, p.id, RunPatch{CostUSD: ptr(&p.cost)})
			sourceOK(t, e)
		}
		v, e = r.SwarmSpend(ctx, "s")
		sourceOK(t, e)
		sourceEq(t, v.TotalRuns, int64(3))
		if math.Abs(v.CostUSD-2) >= 1e-9 {
			t.Fatal(v)
		}
	})
	t.Run("fail_running_only_hits_non_terminal_runs", func(t *testing.T) {
		r := New(privateStore(t))
		q := sourceRun(t, r, "s", "a", nil)
		running := sourceRun(t, r, "s", "b", nil)
		done := sourceRun(t, r, "s", "c", nil)
		_, e := r.UpdateRun(ctx, running.ID, RunPatch{Status: ptr("running")})
		sourceOK(t, e)
		_, e = r.UpdateRun(ctx, done.ID, RunPatch{Status: ptr("done")})
		sourceOK(t, e)
		n, e := r.FailRunning(ctx, "interrupted")
		sourceOK(t, e)
		sourceEq(t, n, uint64(2))
		for _, p := range []struct{ id, status string }{{q.ID, "stopped"}, {running.ID, "stopped"}, {done.ID, "done"}} {
			v, e := r.GetRun(ctx, p.id)
			sourceOK(t, e)
			sourceEq(t, v.Status, p.status)
		}
	})
	t.Run("recovery_never_replays_success_from_an_older_attempt", func(t *testing.T) {
		r := New(privateStore(t))
		task := sourceTask(t, r, "s", "in_progress")
		run := sourceRun(t, r, "s", "a", &task.ID)
		raw := json.RawMessage(`{"status":"done"}`)
		_, e := r.UpdateRun(ctx, run.ID, RunPatch{Status: ptr("done"), Result: ptr(&raw)})
		sourceOK(t, e)
		sourceRun(t, r, "s", "a", &task.ID)
		_, e = r.FailRunning(ctx, "restart")
		sourceOK(t, e)
		pending, e := r.PendingTaskResults(ctx, "s")
		sourceOK(t, e)
		sourceEq(t, len(pending), 0)
		task, e = r.GetTask(ctx, task.ID)
		sourceOK(t, e)
		sourceEq(t, task.Status, "todo")
	})
	t.Run("ready_tasks_respects_dependencies", func(t *testing.T) {
		r := New(privateStore(t))
		dep := sourceTask(t, r, "s", "todo")
		input := taskInput("s", "todo")
		input.DependsOn = json.RawMessage(`["` + dep.ID + `"]`)
		blocked, e := r.CreateTask(ctx, input)
		sourceOK(t, e)
		ready, e := r.ReadyTasks(ctx, "s")
		sourceOK(t, e)
		sourceEq(t, len(ready), 1)
		sourceEq(t, ready[0].ID, dep.ID)
		_, e = r.UpdateTask(ctx, dep.ID, TaskPatch{Status: ptr("done")})
		sourceOK(t, e)
		ready, e = r.ReadyTasks(ctx, "s")
		sourceOK(t, e)
		sourceEq(t, len(ready), 1)
		sourceEq(t, ready[0].ID, blocked.ID)
	})
	t.Run("budget_run_queries_and_attempt_numbering", func(t *testing.T) {
		r := New(privateStore(t))
		task := sourceTask(t, r, "s", "todo")
		n, e := r.TotalRunCount(ctx, "s")
		sourceOK(t, e)
		sourceEq(t, n, int64(0))
		n, e = r.TaskRunCount(ctx, task.ID)
		sourceOK(t, e)
		sourceEq(t, n, int64(0))
		a := sourceRun(t, r, "s", "a", &task.ID)
		b := sourceRun(t, r, "s", "b", &task.ID)
		sourceEq(t, a.Attempt, int64(0))
		sourceEq(t, b.Attempt, int64(1))
		n, e = r.TotalRunCount(ctx, "s")
		sourceOK(t, e)
		sourceEq(t, n, int64(2))
		n, e = r.TaskRunCount(ctx, task.ID)
		sourceOK(t, e)
		sourceEq(t, n, int64(2))
		for _, p := range []struct {
			id   string
			cost float64
		}{{a.ID, 1.5}, {b.ID, 2.25}} {
			_, e = r.UpdateRun(ctx, p.id, RunPatch{CostUSD: ptr(&p.cost)})
			sourceOK(t, e)
		}
		cost, e := r.TotalCost(ctx, "s")
		sourceOK(t, e)
		if math.Abs(cost-3.75) >= 1e-9 {
			t.Fatal(cost)
		}
	})
	t.Run("replace_standing_goals_swaps_the_set", func(t *testing.T) {
		r := New(privateStore(t))
		a, b, c := goalInput("s"), goalInput("s"), goalInput("s")
		a.Title = "a"
		b.Title = "b"
		c.Title = "c"
		rows, e := r.ReplaceStandingGoals(ctx, "s", []NewGoal{a, b})
		sourceOK(t, e)
		sourceEq(t, len(rows), 2)
		rows, e = r.ReplaceStandingGoals(ctx, "s", []NewGoal{c})
		sourceOK(t, e)
		var titles []string
		for _, v := range rows {
			titles = append(titles, v.Title)
		}
		sourceEq(t, titles, []string{"c"})
	})
	t.Run("stop_active_runs_with_reason_marks_only_in_flight_runs", func(t *testing.T) {
		r := New(privateStore(t))
		live := sourceRun(t, r, "s", "a", nil)
		done := sourceRun(t, r, "s", "b", nil)
		_, e := r.UpdateRun(ctx, done.ID, RunPatch{Status: ptr("done")})
		sourceOK(t, e)
		ids, e := r.StopActiveRunsWithReason(ctx, "s", "paused")
		sourceOK(t, e)
		sourceEq(t, ids, []string{live.ID})
		v, e := r.GetRun(ctx, live.ID)
		sourceOK(t, e)
		sourceEq(t, v.Status, "stopped")
		sourceEq(t, v.Error, ptr("paused"))
		v, e = r.GetRun(ctx, done.ID)
		sourceOK(t, e)
		sourceEq(t, v.Status, "done")
	})
	t.Run("fail_running_requeues_stranded_in_progress_tasks", func(t *testing.T) {
		r := New(privateStore(t))
		stranded := sourceTask(t, r, "s", "in_progress")
		parent := sourceTask(t, r, "s", "in_progress")
		input := taskInput("s", "todo")
		input.ParentTaskID = &parent.ID
		_, e := r.CreateTask(ctx, input)
		sourceOK(t, e)
		sourceRun(t, r, "s", "a", &stranded.ID)
		_, e = r.FailRunning(ctx, "interrupted")
		sourceOK(t, e)
		a, e := r.GetTask(ctx, stranded.ID)
		sourceOK(t, e)
		sourceEq(t, a.Status, "todo")
		a, e = r.GetTask(ctx, parent.ID)
		sourceOK(t, e)
		sourceEq(t, a.Status, "in_progress")
	})
	t.Run("busy_agents_and_task_status_counts", func(t *testing.T) {
		r := New(privateStore(t))
		task := sourceTask(t, r, "s", "todo")
		sourceTask(t, r, "s", "todo")
		sourceTask(t, r, "s", "done")
		sourceRun(t, r, "s", "a1", &task.ID)
		b := sourceRun(t, r, "s", "a2", &task.ID)
		_, e := r.UpdateRun(ctx, b.ID, RunPatch{Status: ptr("done")})
		sourceOK(t, e)
		busy, e := r.BusyAgents(ctx, "s")
		sourceOK(t, e)
		_, a1 := busy["a1"]
		_, a2 := busy["a2"]
		sourceEq(t, a1, true)
		sourceEq(t, a2, false)
		active, e := r.AgentHasActiveRun(ctx, "a1")
		sourceOK(t, e)
		sourceEq(t, a1, active)
		counts, e := r.TaskStatusCounts(ctx, "s")
		sourceOK(t, e)
		sourceEq(t, counts["todo"], int64(2))
		sourceEq(t, counts["done"], int64(1))
		n, e := r.CountTasks(ctx, "s")
		sourceOK(t, e)
		sourceEq(t, n, int64(3))
	})
	t.Run("fail_running_refunds_interrupted_attempt", func(t *testing.T) {
		r := New(privateStore(t))
		task := sourceTask(t, r, "s", "in_progress")
		idle := sourceTask(t, r, "s", "todo")
		for _, id := range []string{task.ID, idle.ID} {
			n, e := r.BumpTaskAttempt(ctx, id)
			sourceOK(t, e)
			sourceEq(t, n, int64(1))
		}
		sourceRun(t, r, "s", "a", &task.ID)
		n, e := r.FailRunning(ctx, "restart")
		sourceOK(t, e)
		sourceEq(t, n, uint64(1))
		task, e = r.GetTask(ctx, task.ID)
		sourceOK(t, e)
		sourceEq(t, task.Attempts, int64(0))
		idle, e = r.GetTask(ctx, idle.ID)
		sourceOK(t, e)
		sourceEq(t, idle.Attempts, int64(1))
	})
	t.Run("fail_running_does_not_refund_uncharged_verify_turns", func(t *testing.T) {
		r := New(privateStore(t))
		task := sourceTask(t, r, "s", "verifying")
		n, e := r.BumpTaskAttempt(ctx, task.ID)
		sourceOK(t, e)
		sourceEq(t, n, int64(1))
		in := runInput("s", "a", &task.ID)
		in.Kind = "verify"
		_, e = r.CreateRun(ctx, in)
		sourceOK(t, e)
		_, e = r.FailRunning(ctx, "restart")
		sourceOK(t, e)
		task, e = r.GetTask(ctx, task.ID)
		sourceOK(t, e)
		sourceEq(t, task.Attempts, int64(1))
	})
	t.Run("task_prompt_editor_round_trips_and_survives_a_status_move", func(t *testing.T) {
		r := New(privateStore(t))
		task := sourceTask(t, r, "s", "todo")
		who, e := r.TaskPromptEditor(ctx, task.ID)
		sourceOK(t, e)
		sourceEq(t, who, (*string)(nil))
		sourceOK(t, r.SetTaskPromptEditor(ctx, task.ID, "bob"))
		_, e = r.UpdateTask(ctx, task.ID, TaskPatch{Status: ptr("in_progress")})
		sourceOK(t, e)
		who, e = r.TaskPromptEditor(ctx, task.ID)
		sourceOK(t, e)
		sourceEq(t, who, ptr("bob"))
		sourceOK(t, r.SetTaskPromptEditor(ctx, task.ID, "carol"))
		who, e = r.TaskPromptEditor(ctx, task.ID)
		sourceOK(t, e)
		sourceEq(t, who, ptr("carol"))
	})
}

func TestSourceHotSwarmQueriesUseIndexes(t *testing.T) {
	r := New(privateStore(t))
	for _, p := range [][2]string{
		{"SELECT COALESCE(SUM(cost_usd),0.0) FROM swarm_runs WHERE project_id='p'", "USING COVERING INDEX idx_swarm_runs_project_cost"},
		{"SELECT COUNT(*) AS n,COALESCE(SUM(cost_usd),0.0) AS spend FROM swarm_runs WHERE swarm_id='s'", "USING COVERING INDEX idx_swarm_runs_swarm_cost"},
		{"SELECT * FROM swarm_tasks WHERE swarm_id='s' AND status='todo' ORDER BY order_idx,created_at", "idx_swarm_tasks_swarm_status_order"},
		{"SELECT id FROM swarm_tasks WHERE swarm_id='s' AND status='done'", "idx_swarm_tasks_swarm_status_order"},
		{"SELECT DISTINCT agent_id FROM swarm_runs WHERE swarm_id='s' AND status IN('queued','running','waiting')", "USING INDEX"},
		{"SELECT status,COUNT(*) FROM swarm_tasks WHERE swarm_id='s' GROUP BY status", "USING COVERING INDEX idx_swarm_tasks_swarm_status_order"},
	} {
		rows, e := r.store.Reader.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+p[0])
		sourceOK(t, e)
		plan := ""
		for rows.Next() {
			var a, b, c int
			var detail string
			sourceOK(t, rows.Scan(&a, &b, &c, &detail))
			plan += detail + " | "
		}
		sourceOK(t, rows.Err())
		sourceOK(t, rows.Close())
		if !strings.Contains(plan, p[1]) || strings.Contains(plan, "SCAN swarm_") {
			t.Fatal(p, plan)
		}
		if !strings.Contains(p[0], "created_at") && !strings.Contains(p[0], "DISTINCT") && strings.Contains(plan, "TEMP B-TREE") {
			t.Fatal(p, plan)
		}
	}
}
