package swarmrepo

import (
	"context"
	"encoding/json"
	"otto/internal/orderedjson"
	"testing"
)

// Source inputs are Values, not recursively reparsed serializations. These
// controls distinguish fresh patch materialization from selected row retention.
func TestSourceFreshJSONPatchesMaterializeOnce(t *testing.T) {
	const fresh = `{"n":8.016964310355091e-172,"f":1.0,"u":18446744073709551615}`
	const once = `{"n":8.016964310355092e-172,"f":1.0,"u":18446744073709551615}`
	ctx := context.Background()
	for _, kind := range []string{"swarm", "agent", "project", "task", "run", "guarded_run", "goal"} {
		t.Run(kind, func(t *testing.T) {
			r := New(privateStore(t))
			raw := json.RawMessage(fresh)
			var table, column, id string
			var e error
			switch kind {
			case "swarm":
				v, e := r.CreateSwarm(ctx, swarmInput())
				sourceOK(t, e)
				table, column, id = "swarms", "config_json", v.ID
				_, e = r.UpdateSwarm(ctx, id, SwarmPatch{Config: &raw})
				sourceOK(t, e)
			case "agent":
				v, e := r.CreateAgent(ctx, agentInput("s", nil))
				sourceOK(t, e)
				table, column, id = "swarm_agents", "skills_json", v.ID
				_, e = r.UpdateAgent(ctx, id, AgentPatch{Skills: &raw})
				sourceOK(t, e)
			case "project":
				v, e := r.CreateProject(ctx, projectInput("s", nil))
				sourceOK(t, e)
				table, column, id = "swarm_projects", "skills_json", v.ID
				_, e = r.UpdateProject(ctx, id, ProjectPatch{Skills: &raw})
				sourceOK(t, e)
			case "task":
				v, e := r.CreateTask(ctx, taskInput("s", "todo"))
				sourceOK(t, e)
				table, column, id = "swarm_tasks", "depends_on_json", v.ID
				_, e = r.UpdateTask(ctx, id, TaskPatch{DependsOn: &raw})
				sourceOK(t, e)
			case "run", "guarded_run":
				v, e := r.CreateRun(ctx, runInput("s", "a", nil))
				sourceOK(t, e)
				table, column, id = "swarm_runs", "result_json", v.ID
				if kind == "run" {
					_, e = r.UpdateRun(ctx, id, RunPatch{Result: ptr(&raw)})
				} else {
					_, e = r.UpdateRunIfStatus(ctx, id, []string{"queued"}, RunPatch{Result: ptr(&raw)})
				}
				sourceOK(t, e)
			case "goal":
				v, e := r.CreateGoal(ctx, goalInput("s"))
				sourceOK(t, e)
				table, column, id = "swarm_goals", "verdict_json", v.ID
				_, e = r.UpdateGoal(ctx, id, GoalPatch{Verdict: ptr(&raw)})
				sourceOK(t, e)
			}
			var stored string
			e = r.store.Reader.QueryRowContext(ctx, "SELECT "+column+" FROM "+table+" WHERE id=?", id).Scan(&stored)
			sourceOK(t, e)
			sourceEq(t, stored, once)
		})
	}
}
func TestSourceScheduleCurrentAndMergeOutputAreAlreadyMaterialized(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []string{"keep", "merge"} {
		t.Run(mode, func(t *testing.T) {
			r := New(privateStore(t))
			a, e := r.CreateAgent(ctx, agentInput("s", nil))
			sourceOK(t, e)
			_, e = r.exec(ctx, "fixture", "UPDATE swarm_agents SET schedule_json=? WHERE id=?", `{"cadence":"interval","every_min":60,"enabled":true,"last_run":8.016964310355091e-172,"armed_at":"old"}`, a.ID)
			sourceOK(t, e)
			patch := AgentPatch{Name: ptr("renamed")}
			if mode == "merge" {
				fresh := json.RawMessage(`{"cadence":"interval","every_min":60,"enabled":true,"directive":"new","private_number":8.016964310355091e-172}`)
				patch.Schedule = ptr(&fresh)
			}
			_, e = r.UpdateAgent(ctx, a.ID, patch)
			sourceOK(t, e)
			var stored string
			sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT schedule_json FROM swarm_agents WHERE id=?", a.ID).Scan(&stored))
			value, e := orderedjson.DecodeMaterialized([]byte(stored))
			sourceOK(t, e)
			obj := value.(*orderedjson.Object)
			cursor, _ := obj.Get("last_run")
			encoded, e := orderedjson.Marshal(cursor)
			sourceOK(t, e)
			sourceEq(t, string(encoded), "8.016964310355092e-172")
			if mode == "merge" {
				n, _ := obj.Get("private_number")
				encoded, e = orderedjson.Marshal(n)
				sourceOK(t, e)
				sourceEq(t, string(encoded), "8.016964310355092e-172")
				armed, _ := obj.Get("armed_at")
				sourceEq(t, armed, "old")
			}
		})
	}
}
func TestSourceGuardedRunUnchangedJSONIsNotReparsed(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	run := sourceRun(t, r, "s", "a", nil)
	_, e := r.exec(ctx, "fixture", "UPDATE swarm_runs SET result_json=? WHERE id=?", `{"n":8.016964310355091e-172}`, run.ID)
	sourceOK(t, e)
	v, e := r.UpdateRunIfStatus(ctx, run.ID, []string{"queued"}, RunPatch{Status: ptr("done")})
	sourceOK(t, e)
	if v == nil {
		t.Fatal("guarded update not applied")
	}
	var raw string
	sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT result_json FROM swarm_runs WHERE id=?", run.ID).Scan(&raw))
	sourceEq(t, raw, `{"n":8.016964310355092e-172}`)
}
