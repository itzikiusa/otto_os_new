package swarmrepo

import (
	"context"
	"testing"
)

func TestIndependentSwarmUnrelatedUpdatesPreserveMaterializedJSONBits(t *testing.T) {
	// Pinned actual Rust ValueReq oracle row0 in orderedjson/testdata:
	// 8.016964310355091e-172 materializes to 8.016964310355092e-172.
	const raw = `{"n":8.016964310355091e-172}`
	const once = `{"n":8.016964310355092e-172}`
	ctx := context.Background()
	for _, kind := range []string{"swarm", "agent", "project", "task", "run", "goal"} {
		t.Run(kind, func(t *testing.T) {
			r := New(privateStore(t))
			var table, column, id string
			var update func() error
			switch kind {
			case "swarm":
				v, e := r.CreateSwarm(ctx, swarmInput())
				sourceOK(t, e)
				table, column, id = "swarms", "config_json", v.ID
				update = func() error { _, e := r.UpdateSwarm(ctx, id, SwarmPatch{Name: ptr("private renamed")}); return e }
			case "agent":
				v, e := r.CreateAgent(ctx, agentInput("s", nil))
				sourceOK(t, e)
				table, column, id = "swarm_agents", "skills_json", v.ID
				update = func() error { _, e := r.UpdateAgent(ctx, id, AgentPatch{Name: ptr("private renamed")}); return e }
			case "project":
				v, e := r.CreateProject(ctx, projectInput("s", nil))
				sourceOK(t, e)
				table, column, id = "swarm_projects", "skills_json", v.ID
				update = func() error { _, e := r.UpdateProject(ctx, id, ProjectPatch{Name: ptr("private renamed")}); return e }
			case "task":
				v, e := r.CreateTask(ctx, taskInput("s", "todo"))
				sourceOK(t, e)
				table, column, id = "swarm_tasks", "labels_json", v.ID
				update = func() error { _, e := r.UpdateTask(ctx, id, TaskPatch{Title: ptr("private renamed")}); return e }
			case "run":
				v, e := r.CreateRun(ctx, runInput("s", "a", nil))
				sourceOK(t, e)
				table, column, id = "swarm_runs", "result_json", v.ID
				update = func() error { _, e := r.UpdateRun(ctx, id, RunPatch{Status: ptr("done")}); return e }
			case "goal":
				v, e := r.CreateGoal(ctx, goalInput("s"))
				sourceOK(t, e)
				table, column, id = "swarm_goals", "verdict_json", v.ID
				update = func() error { _, e := r.UpdateGoal(ctx, id, GoalPatch{Title: ptr("private renamed")}); return e }
			}
			// Only these fixed fixture-owned table/column literals enter SQL.
			_, e := r.exec(ctx, "private source-number fixture", "UPDATE "+table+" SET "+column+"=? WHERE id=?", raw, id)
			sourceOK(t, e)
			sourceOK(t, update())
			var stored string
			sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT "+column+" FROM "+table+" WHERE id=?", id).Scan(&stored))
			if stored != once {
				t.Fatalf("unchanged source Value reparsed: got%s want%s", stored, once)
			}
		})
	}
}
