package swarmrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/swarmrules"
	"strings"
)

const UnstartedScheduledStop = swarmrules.UnstartedScheduledStop

func notUnstartedScheduledStop(alias string) string {
	return swarmrules.NotUnstartedScheduledStop(alias)
}

var reservationConflict = core.Error{Kind: core.Conflict, Detail: "swarm stopped, paused with a reason, agent busy, or run capacity exhausted"}

func reserveRunOn(ctx context.Context, tx *sql.Tx, id string, r NewRun, allowPaused bool) (int64, error) {
	return txExec(ctx, tx, "reserve run", `INSERT INTO swarm_runs(id,swarm_id,workspace_id,project_id,task_id,agent_id,kind,trigger,status,attempt,enqueued_at)
SELECT ?,s.id,?,?,?,?,?,?,'queued',(SELECT COUNT(*) FROM swarm_runs WHERE task_id=?),? FROM swarms s WHERE s.id=? AND s.workspace_id=? AND COALESCE(s.pause_reason,'')='' AND(s.status='active' OR(? AND s.status='paused'))
AND NOT EXISTS(SELECT 1 FROM swarm_runs WHERE agent_id=? AND status IN('queued','running','waiting'))
AND(SELECT COUNT(*) FROM swarm_runs WHERE swarm_id=s.id AND status IN('queued','running','waiting'))<MAX(1,COALESCE(json_extract(s.config_json,'$.max_parallel_sessions'),4))
AND(s.max_total_runs IS NULL OR((SELECT COUNT(*) FROM swarm_runs WHERE swarm_id=s.id AND `+notUnstartedScheduledStop("")+`)+COALESCE(s.pruned_runs,0))<s.max_total_runs)`, id, r.WorkspaceID, r.ProjectID, r.TaskID, r.AgentID, r.Kind, r.Trigger, r.TaskID, chronotime.Now().RFC3339(), r.SwarmID, r.WorkspaceID, allowPaused, r.AgentID)
}
func (r *Repository) ReserveRun(ctx context.Context, n NewRun, allowPaused bool) (SwarmRun, error) {
	id := core.NewID()
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		count, e := reserveRunOn(ctx, tx, id, n, allowPaused)
		if e != nil {
			return e
		}
		if count == 0 {
			return reservationConflict
		}
		return nil
	})
	if e != nil {
		return SwarmRun{}, convertedError("reserve run", e)
	}
	return r.GetRun(ctx, id)
}
func (r *Repository) CreateRun(ctx context.Context, n NewRun) (SwarmRun, error) {
	id := core.NewID()
	attempt := int64(0)
	if n.TaskID != nil {
		attempt, _ = r.TaskRunCount(ctx, *n.TaskID)
	}
	_, e := r.exec(ctx, "create run", `INSERT INTO swarm_runs(id,swarm_id,workspace_id,project_id,task_id,agent_id,kind,trigger,status,attempt,enqueued_at) VALUES(?,?,?,?,?,?,?,?,'queued',?,?)`, id, n.SwarmID, n.WorkspaceID, n.ProjectID, n.TaskID, n.AgentID, n.Kind, n.Trigger, attempt, chronotime.Now().RFC3339())
	if e != nil {
		return SwarmRun{}, e
	}
	return r.GetRun(ctx, id)
}
func (r *Repository) GetRun(ctx context.Context, id string) (SwarmRun, error) {
	v, e := scanRun(r.store.Reader.QueryRowContext(ctx, "SELECT "+runColumns+" FROM swarm_runs WHERE id=?", id))
	return v, convertedError("get run", e)
}
func (r *Repository) RunStatus(ctx context.Context, id string) (*string, error) {
	var s string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT status FROM swarm_runs WHERE id=?", id).Scan(&s)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, convertedError("get run status", e)
	}
	return &s, nil
}
func runPatchArgs(c SwarmRun, p RunPatch) ([]any, error) {
	return runPatchArgsWithResult(c, p, false)
}
func runPatchArgsWithResult(c SwarmRun, p RunPatch, materializedResult bool) ([]any, error) {
	var result *string
	var e error
	if materializedResult && p.Result != nil && *p.Result != nil {
		var text string
		text, e = materializedJSONText(**p.Result)
		result = &text
	} else {
		result, e = patchedOptionalJSONText(p.Result, c.Result)
	}
	if e != nil {
		return nil, e
	}
	return []any{pick(p.SessionID, c.SessionID), pick(p.Status, c.Status), pick(p.Attempt, c.Attempt), pick(p.Summary, c.Summary), result, pick(p.Error, c.Error), pick(p.TokensInput, c.TokensInput), pick(p.TokensOutput, c.TokensOutput), pick(p.CostUSD, c.CostUSD), optionalTimestamp(pick(p.StartedAt, c.StartedAt)), optionalTimestamp(pick(p.FinishedAt, c.FinishedAt))}, nil
}

const updateRunSQL = `UPDATE swarm_runs SET session_id=?,status=?,attempt=?,summary=?,result_json=?,error=?,tokens_input=?,tokens_output=?,cost_usd=?,started_at=?,finished_at=? WHERE id=?`

func (r *Repository) UpdateRun(ctx context.Context, id string, p RunPatch) (SwarmRun, error) {
	return r.updateRun(ctx, id, p, false)
}

// UpdateRunMaterializedResult accepts only Result as a trusted, already captured
// source Value. Fresh UpdateRun and every other patch field retain their source
// input semantics; SQL-null and Some(JSON-null) remain distinct.
func (r *Repository) UpdateRunMaterializedResult(ctx context.Context, id string, p RunPatch) (SwarmRun, error) {
	return r.updateRun(ctx, id, p, true)
}
func (r *Repository) updateRun(ctx context.Context, id string, p RunPatch, materializedResult bool) (SwarmRun, error) {
	c, e := r.GetRun(ctx, id)
	if e != nil {
		return c, e
	}
	args, e := runPatchArgsWithResult(c, p, materializedResult)
	if e != nil {
		return SwarmRun{}, e
	}
	args = append(args, id)
	_, e = r.exec(ctx, "update run", updateRunSQL, args...)
	if e != nil {
		return SwarmRun{}, e
	}
	return r.GetRun(ctx, id)
}
func (r *Repository) UpdateRunIfStatus(ctx context.Context, id string, expected []string, p RunPatch) (*SwarmRun, error) {
	c, e := r.GetRun(ctx, id)
	if e != nil {
		return nil, e
	}
	hit := false
	for _, s := range expected {
		if c.Status == s {
			hit = true
			break
		}
	}
	if !hit {
		return nil, nil
	}
	args, e := runPatchArgs(c, p)
	if e != nil {
		return nil, e
	}
	args = append(args, id)
	for _, s := range expected {
		args = append(args, s)
	}
	n, e := r.exec(ctx, "update run (guarded)", updateRunSQL+" AND status IN("+strings.TrimSuffix(strings.Repeat("?,", len(expected)), ",")+")", args...)
	if e != nil {
		return nil, e
	}
	if n == 0 {
		return nil, nil
	}
	v, e := r.GetRun(ctx, id)
	return &v, e
}
func (r *Repository) count(ctx context.Context, label, sql string, args ...any) (int64, error) {
	var n int64
	e := r.store.Reader.QueryRowContext(ctx, sql, args...).Scan(&n)
	return n, convertedError(label, e)
}
func (r *Repository) RunningCount(ctx context.Context, id string) (int64, error) {
	return r.count(ctx, "running count", "SELECT COUNT(*) FROM swarm_runs WHERE swarm_id=? AND status IN('running','waiting')", id)
}
func (r *Repository) ActiveRunCount(ctx context.Context, id string) (int64, error) {
	return r.count(ctx, "active run count", "SELECT COUNT(*) FROM swarm_runs WHERE swarm_id=? AND status IN('queued','running','waiting')", id)
}
func (r *Repository) TotalRunCount(ctx context.Context, id string) (int64, error) {
	return r.count(ctx, "total run count", "SELECT COUNT(*) FROM swarm_runs WHERE swarm_id=? AND "+notUnstartedScheduledStop(""), id)
}
func (r *Repository) TotalCost(ctx context.Context, id string) (float64, error) {
	var n float64
	e := r.store.Reader.QueryRowContext(ctx, "SELECT COALESCE(SUM(cost_usd),0.0) FROM swarm_runs WHERE swarm_id=? AND "+notUnstartedScheduledStop(""), id).Scan(&n)
	return n, convertedError("total cost", e)
}
func (r *Repository) SwarmSpend(ctx context.Context, id string) (SwarmSpend, error) {
	var v SwarmSpend
	predicate := notUnstartedScheduledStop("")
	e := r.store.Reader.QueryRowContext(ctx, `SELECT(SELECT COUNT(*) FROM swarm_runs WHERE swarm_id=?1 AND `+predicate+`)+COALESCE((SELECT pruned_runs FROM swarms WHERE id=?1),0),COALESCE((SELECT SUM(cost_usd) FROM swarm_runs WHERE swarm_id=?1 AND `+predicate+`),0.0)+COALESCE((SELECT pruned_cost_usd FROM swarms WHERE id=?1),0.0)`, id).Scan(&v.TotalRuns, &v.CostUSD)
	return v, convertedError("swarm spend", e)
}
func (r *Repository) TaskRunCount(ctx context.Context, id string) (int64, error) {
	return r.count(ctx, "task run count", "SELECT COUNT(*) FROM swarm_runs WHERE task_id=?", id)
}
func (r *Repository) AgentHasActiveRun(ctx context.Context, id string) (bool, error) {
	n, e := r.count(ctx, "agent active run", "SELECT COUNT(*) FROM swarm_runs WHERE agent_id=? AND status IN('queued','running','waiting')", id)
	return n > 0, e
}
func scanString(s scanner) (string, error) { var v string; e := s.Scan(&v); return v, e }
func (r *Repository) BusyAgents(ctx context.Context, id string) (map[string]struct{}, error) {
	ids, e := queryRows(ctx, r.store.Reader, "busy agents", "SELECT DISTINCT agent_id FROM swarm_runs WHERE swarm_id=? AND status IN('queued','running','waiting')", scanString, id)
	if e != nil {
		return nil, e
	}
	out := map[string]struct{}{}
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out, nil
}
func (r *Repository) TaskStatusCounts(ctx context.Context, id string) (map[string]int64, error) {
	type pair struct {
		s string
		n int64
	}
	rows, e := queryRows(ctx, r.store.Reader, "task status counts", "SELECT status,COUNT(*) FROM swarm_tasks WHERE swarm_id=? GROUP BY status", func(s scanner) (pair, error) { var p pair; e := s.Scan(&p.s, &p.n); return p, e }, id)
	if e != nil {
		return nil, e
	}
	out := map[string]int64{}
	for _, v := range rows {
		out[v.s] = v.n
	}
	return out, nil
}
func (r *Repository) ListRuns(ctx context.Context, f RunFilter) ([]SwarmRun, error) {
	return r.listRuns(ctx, f, false)
}
func (r *Repository) ListRunsLite(ctx context.Context, f RunFilter) ([]SwarmRun, error) {
	return r.listRuns(ctx, f, true)
}
func (r *Repository) listRuns(ctx context.Context, f RunFilter, lite bool) ([]SwarmRun, error) {
	cols := runColumns
	if lite {
		cols = strings.Replace(cols, "result_json", "CASE WHEN kind='recruit' THEN result_json END AS result_json", 1)
	}
	q := "SELECT " + cols + " FROM swarm_runs WHERE 1=1"
	args := []any{}
	for _, p := range []struct {
		key string
		v   *string
	}{{"workspace_id", f.WorkspaceID}, {"swarm_id", f.SwarmID}, {"project_id", f.ProjectID}, {"agent_id", f.AgentID}, {"status", f.Status}} {
		if p.v != nil {
			q += " AND " + p.key + "=?"
			args = append(args, *p.v)
		}
	}
	return queryRows(ctx, r.store.Reader, "list runs", q+" ORDER BY enqueued_at DESC LIMIT 500", scanRun, args...)
}
func (r *Repository) LatestTaskSessions(ctx context.Context, id string) (map[string]string, error) {
	type p struct{ task, session, at string }
	rows, e := queryRows(ctx, r.store.Reader, "latest task sessions", "SELECT task_id,session_id,MAX(enqueued_at) FROM swarm_runs WHERE swarm_id=? AND task_id IS NOT NULL AND session_id IS NOT NULL GROUP BY task_id", func(s scanner) (p, error) { var v p; e := s.Scan(&v.task, &v.session, &v.at); return v, e }, id)
	if e != nil {
		return nil, e
	}
	out := map[string]string{}
	for _, v := range rows {
		out[v.task] = v.session
	}
	return out, nil
}
