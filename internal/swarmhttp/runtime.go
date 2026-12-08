package swarmhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"otto/internal/swarm"
	swruntime "otto/internal/swarm/runtime"
	"otto/internal/swarmrepo"
	"reflect"
	"strings"
)

func (h *Handler) emitGoal(g swarmrepo.SwarmGoal) {
	raw, _ := swarm.MarshalModelJSON(g)
	_, _ = h.bindings.Events.Publish(events.SwarmGoalUpdated{WorkspaceID: g.WorkspaceID, SwarmID: g.SwarmID, TaskID: g.TaskID, Goal: raw})
}
func (h *Handler) dispatchRuntime(w http.ResponseWriter, r *http.Request, a auth.Context, op string, p map[string]string) (any, int, error) {
	ctx, u := r.Context(), a.EffectiveUser
	repo, host := h.bindings.Repository, h.options.Runtime
	controls := h.bindings.Service.Control()
	role := auth.Editor
	if r.Method == "GET" || r.Method == "HEAD" {
		role = auth.Viewer
	}
	done := func(v any, e error) (any, int, error) { return v, 200, e }
	fail := func(e error) (any, int, error) { return nil, 0, e }
	switch op {
	case "start", "pause", "abort", "resume", "agent-stop":
		var q map[string]*string
		var e error
		if op == "agent-stop" {
			q, e = parseQuery(r, "kind")
			if e != nil {
				return failQuery(w, e)
			}
		}
		if e = h.check(ctx, u, p["id"], role); e != nil {
			return fail(e)
		}
		row, e := repo.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if row.WorkspaceID != p["id"] {
			return fail(core.Error{Kind: core.NotFound, Detail: "swarm " + row.ID})
		}
		switch op {
		case "start":
			v, e := host.Activate(ctx, row.WorkspaceID, row.ID, swruntime.ActivateUserStart)
			return done(v, e)
		case "resume":
			v, e := host.Activate(ctx, row.WorkspaceID, row.ID, swruntime.ActivateResume)
			return done(v, e)
		case "pause":
			v, e := host.Pause(ctx, row.WorkspaceID, row.ID)
			return done(v, e)
		case "abort":
			v, e := host.Abort(ctx, row.WorkspaceID, row.ID)
			return done(v, e)
		case "agent-stop":
			kind := q["kind"]
			if kind != nil && *kind == "" {
				kind = nil
			}
			if kind != nil && *kind != "plan" && *kind != "recruit" {
				return fail(core.Error{Kind: core.Invalid, Detail: "unknown agent kind '" + *kind + "' (want plan|recruit)"})
			}
			return done(map[string]any{"ok": true, "stopped": host.StopMeta(ctx, row.ID, kind)}, nil)
		}
	case "recruit":
		req, e := decode[swarm.RecruitReq](w, r, swarm.RecruitReqSchema)
		if e != nil {
			return fail(e)
		}
		v, e := host.Recruit(ctx, u, p["id"], req)
		return done(v, e)
	case "plan":
		_, e := decode[swarm.PlanReq](w, r, swarm.PlanReqSchema)
		if e != nil {
			return fail(e)
		}
		v, e := host.Plan(ctx, u, p["id"], p["pid"])
		return done(v, e)
	case "run-task":
		row, e := repo.GetTask(ctx, p["tid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := host.RunTask(ctx, row.ID)
		return done(v, e)
	case "stop-run":
		row, e := repo.GetRun(ctx, p["rid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := host.StopRun(ctx, row.ID)
		return done(v, e)
	case "clear-project", "delete-project":
		row, e := repo.GetProject(ctx, p["pid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		if op == "delete-project" {
			return nil, 204, host.DeleteProject(ctx, row.ID)
		}
		v, e := host.ClearProject(ctx, row.ID)
		return done(v, e)
	case "delete-swarm":
		row, e := repo.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		return nil, 204, host.DeleteSwarm(ctx, row.ID)
	case "task-goals", "project-goals", "create-task-goal", "create-project-goal":
		var req createGoal
		var e error
		if strings.HasPrefix(op, "create-") {
			req, e = decodePlain[createGoal](w, r, createGoalSchema)
			if e != nil {
				return fail(e)
			}
		}
		var sid, ws string
		var project, task *string
		if strings.Contains(op, "task-goal") {
			row, e := repo.GetTask(ctx, p["tid"])
			if e != nil {
				return fail(e)
			}
			sid, ws, project, task = row.SwarmID, row.WorkspaceID, &row.ProjectID, &row.ID
		} else {
			row, e := repo.GetProject(ctx, p["pid"])
			if e != nil {
				return fail(e)
			}
			sid, ws, project = row.SwarmID, row.WorkspaceID, &row.ID
		}
		if e = h.check(ctx, u, ws, role); e != nil {
			return fail(e)
		}
		if !strings.HasPrefix(op, "create-") {
			if task != nil {
				v, e := repo.ListGoalsForTask(ctx, *task)
				return done(v, e)
			}
			v, e := repo.ListGoalsForProject(ctx, *project)
			return done(v, e)
		}
		unlock, e := controls.Operation(ctx, sid)
		if e != nil {
			return fail(e)
		}
		defer unlock()
		g, e := repo.CreateGoalBy(ctx, req.newGoal(sid, ws, u.ID, project, task), &u.ID)
		if e == nil {
			h.emitGoal(g)
		}
		return done(g, e)
	case "update-goal", "delete-goal":
		var req swarmrepo.GoalPatch
		var e error
		if op == "update-goal" {
			req, e = decodePlain[swarmrepo.GoalPatch](w, r, updateGoalSchema)
			if e != nil {
				return fail(e)
			}
		}
		cur, e := repo.GetGoal(ctx, p["gid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, cur.WorkspaceID, role); e != nil {
			return fail(e)
		}
		unlock, e := controls.Operation(ctx, cur.SwarmID)
		if e != nil {
			return fail(e)
		}
		defer unlock()
		if op == "delete-goal" {
			return done(map[string]any{}, repo.DeleteGoal(ctx, cur.ID))
		}
		cur, e = repo.GetGoal(ctx, cur.ID)
		if e != nil {
			return fail(e)
		}
		if req.Title != nil && *req.Title != cur.Title || req.Description != nil && *req.Description != cur.Description || req.VerifyCmd != nil && !reflect.DeepEqual(*req.VerifyCmd, cur.VerifyCmd) {
			req.UpdatedBy = &u.ID
		}
		g, e := repo.UpdateGoal(ctx, cur.ID, req)
		if e == nil {
			h.emitGoal(g)
		}
		return done(g, e)
	case "standing-goals", "put-standing-goals":
		var incoming []createGoal
		if op == "put-standing-goals" {
			field := serdejson.Field{Name: "goals", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &createGoalSchema}}
			values, ok := httpjson.Decode(w, r, serdejson.Schema{Name: "StandingGoalsReq", Fields: []serdejson.Field{field}})
			if !ok {
				return fail(extracted)
			}
			var raw []json.RawMessage
			_ = json.Unmarshal(values["goals"], &raw)
			for _, value := range raw {
				fields, parseErr := serdejson.Parse(value, createGoalSchema)
				if parseErr != nil {
					return fail(parseErr)
				}
				v, e := plainFields[createGoal](fields, createGoalSchema)
				if e != nil {
					return fail(e)
				}
				incoming = append(incoming, v)
			}
		}
		row, e := repo.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		if op == "standing-goals" {
			if h.check(ctx, u, row.WorkspaceID, auth.Editor) == nil {
				host.EnsureStandingGoals(ctx, row.ID, row.WorkspaceID, row.CreatedBy)
			}
			v, e := repo.ListStandingGoals(ctx, row.ID)
			return done(v, e)
		}
		goals := []swarmrepo.NewGoal{}
		for i, v := range incoming {
			g := v.newGoal(row.ID, row.WorkspaceID, u.ID, nil, nil)
			g.Kind = "standing"
			g.OrderIdx = int64(i)
			goals = append(goals, g)
		}
		unlock, e := controls.Operation(ctx, row.ID)
		if e != nil {
			return fail(e)
		}
		defer unlock()
		v, e := repo.ReplaceStandingGoalsBy(ctx, row.ID, goals, &u.ID)
		return done(v, e)
	case "verify", "stop-verify", "verification":
		row, e := repo.GetTask(ctx, p["tid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		if op == "stop-verify" {
			host.StopTaskVerification(ctx, row.ID)
			return done(map[string]any{"stopped": true}, nil)
		}
		if op == "verification" {
			goals, e := repo.ListGoalsForTask(ctx, row.ID)
			return done(map[string]any{"running": controls.IsVerifying(row.ID), "task_status": row.Status, "goals": goals}, e)
		}
		unlock, e := controls.Operation(ctx, row.SwarmID)
		if e != nil {
			return fail(e)
		}
		defer unlock()
		row, e = repo.GetTask(ctx, row.ID)
		if e != nil {
			return fail(e)
		}
		team, e := repo.GetSwarm(ctx, row.SwarmID)
		if e != nil {
			return fail(e)
		}
		if team.Status != "active" {
			return fail(core.Error{Kind: core.Invalid, Detail: "resume the swarm before verification"})
		}
		if controls.IsVerifying(row.ID) {
			return done(map[string]any{"started": false, "reason": "already verifying"}, nil)
		}
		if row.AssigneeAgentID == nil {
			return fail(core.Error{Kind: core.Invalid, Detail: "task has no assignee to verify"})
		}
		goals, e := repo.ListGoalsForTask(ctx, row.ID)
		if e != nil {
			return fail(e)
		}
		for _, g := range goals {
			if row.Status == "done" || g.Status != "passed" && g.Status != "warned" {
				var verdict *json.RawMessage
				if _, e = repo.UpdateGoal(ctx, g.ID, swarmrepo.GoalPatch{Status: pointer("pending"), Iterations: pointer(int64(0)), Verdict: &verdict}); e != nil {
					return fail(e)
				}
			}
		}
		_, _ = repo.UpdateTask(ctx, row.ID, swarmrepo.TaskPatch{Status: pointer("verifying")})
		if fresh, e := repo.GetTask(ctx, row.ID); e == nil {
			h.emitTask(fresh)
		}
		host.StartVerification(row, *row.AssigneeAgentID)
		return done(map[string]any{"started": true}, nil)
	case "create-trigger":
		req, e := decodePlain[createTrigger](w, r, createTriggerSchema)
		if e != nil {
			return fail(e)
		}
		row, e := repo.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := repo.CreateTrigger(ctx, swarmrepo.NewTrigger{SwarmID: row.ID, WorkspaceID: row.WorkspaceID, Channel: req.Channel, MatchChat: otherwise(req.MatchChat, ""), Keyword: otherwise(req.Keyword, ""), RepoPath: req.RepoPath, AutoStart: otherwise(req.AutoStart, true), Reply: otherwise(req.Reply, true), Enabled: otherwise(req.Enabled, true), CreatedBy: u.ID})
		return done(v, e)
	case "update-trigger", "delete-trigger":
		var req swarmrepo.TriggerPatch
		var e error
		if op == "update-trigger" {
			req, e = decodePlain[swarmrepo.TriggerPatch](w, r, updateTriggerSchema)
			if e != nil {
				return fail(e)
			}
		}
		row, e := repo.GetTrigger(ctx, p["tid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		if op == "delete-trigger" {
			return done(map[string]any{}, repo.DeleteTrigger(ctx, row.ID))
		}
		v, e := repo.UpdateTrigger(ctx, row.ID, req)
		return done(v, e)
	case "triggers", "utilization", "waiting":
		row, e := repo.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		if op == "triggers" {
			v, e := repo.ListTriggers(ctx, row.ID)
			return done(v, e)
		}
		waiting := host.WaitingFor(row.ID)
		if op == "waiting" {
			return done(map[string]any{"swarm_id": row.ID, "waiting": waiting}, nil)
		}
		cap := int64(4)
		var fields map[string]json.RawMessage
		if json.Unmarshal(row.Config, &fields) == nil {
			var n int64
			if json.Unmarshal(fields["max_parallel_sessions"], &n) == nil {
				cap = n
			}
		}
		if cap < 1 {
			cap = 1
		}
		active, e := repo.ActiveRunCount(ctx, row.ID)
		if e != nil {
			return fail(e)
		}
		ready, e := repo.ReadyTasks(ctx, row.ID)
		if e != nil {
			return fail(e)
		}
		counts, e := repo.TaskStatusCounts(ctx, row.ID)
		if e != nil {
			return fail(e)
		}
		busy, e := repo.BusyAgents(ctx, row.ID)
		if e != nil {
			return fail(e)
		}
		agents, e := repo.ListAgents(ctx, row.ID)
		if e != nil {
			return fail(e)
		}
		out := []any{}
		for _, agent := range agents {
			_, active := busy[agent.ID]
			out = append(out, map[string]any{"id": agent.ID, "name": agent.Name, "title": agent.Title, "status": agent.Status, "active_run": active})
		}
		return done(map[string]any{"swarm_id": row.ID, "status": row.Status, "parallel_cap": cap, "active_runs": active, "ready_tasks": len(ready), "tasks_by_status": counts, "agents": out, "waiting": waiting}, nil)
	}
	return fail(core.Error{Kind: core.Internal, Detail: "unmapped Swarm operation"})
}
