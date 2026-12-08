package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type GoalLoopsRepo struct{ store *state.Store }

func NewGoalLoopsRepo(s *state.Store) *GoalLoopsRepo { return &GoalLoopsRepo{store: s} }

type NewGoalLoop struct {
	WorkspaceID, Name, RepoPath string
	Definition                  GoalLoopDefinition
	Limits                      GoalLoopLimits
	Config                      GoalLoopConfig
	CreatedBy                   string
}

const goalColumns = `id,workspace_id,name,repo_path,definition_json,limits_json,config_json,status,phase,iterations_started,current_iteration,progress_pct,context_digest,ledger_json,branch,worktree_path,base_commit,summary,error,run_started_at,elapsed_secs,cost_usd,created_by,created_at,updated_at,finished_at`
const iterColumns = `id,loop_id,workspace_id,idx,status,plan,agents_json,evaluation_json,context_in,context_out,tokens_input,tokens_output,cost_usd,started_at,finished_at`

func timestamp(raw string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return v, internal(fmt.Sprintf("bad timestamp '%s': %v", raw, e))
	}
	return v, nil
}
func optionalTimestamp(raw *string) (*chronotime.Time, error) {
	if raw == nil || *raw == "" {
		return nil, nil
	}
	v, e := timestamp(*raw)
	if e != nil {
		return nil, e
	}
	return &v, nil
}
func scanGoal(row scanner) (v GoalLoop, e error) {
	var definition, limits, config, ledger, status, phase, created, updated string
	var started, finished *string
	var iterations, current, progress, elapsed int64
	e = row.Scan(&v.ID, &v.WorkspaceID, &v.Name, &v.RepoPath, &definition, &limits, &config, &status, &phase, &iterations, &current, &progress, &v.ContextDigest, &ledger, &v.Branch, &v.WorktreePath, &v.BaseCommit, &v.Summary, &v.Error, &started, &elapsed, &v.CostUSD, &v.CreatedBy, &created, &updated, &finished)
	if e != nil {
		return
	}
	for _, entry := range []struct {
		raw, label string
		out        any
	}{{definition, "definition_json", &v.Definition}, {limits, "limits_json", &v.Limits}, {config, "config_json", &v.Config}, {ledger, "ledger_json", &v.Ledger}} {
		if e = json.Unmarshal([]byte(entry.raw), entry.out); e != nil {
			return GoalLoop{}, internal("bad " + entry.label + ": " + e.Error())
		}
	}
	var ok bool
	v.Status, ok = ParseGoalLoopStatus(status)
	if !ok {
		return GoalLoop{}, internal("bad goal-loop status")
	}
	v.Phase = parsePhase(phase)
	v.IterationsStarted = uint32(iterations)
	v.CurrentIteration = uint32(current)
	v.ProgressPct = uint32(progress)
	v.ElapsedSecs = uint64(elapsed)
	v.RunStartedAt, e = optionalTimestamp(started)
	if e != nil {
		return
	}
	v.CreatedAt, e = timestamp(created)
	if e != nil {
		return
	}
	v.UpdatedAt, e = timestamp(updated)
	if e != nil {
		return
	}
	v.FinishedAt, e = optionalTimestamp(finished)
	return
}
func scanIteration(row scanner) (v GoalLoopIteration, e error) {
	var agents, started string
	var evaluation, finished *string
	var idx, input, output int64
	e = row.Scan(&v.ID, &v.LoopID, &v.WorkspaceID, &idx, &v.Status, &v.Plan, &agents, &evaluation, &v.ContextIn, &v.ContextOut, &input, &output, &v.CostUSD, &started, &finished)
	if e != nil {
		return
	}
	v.Idx = uint32(idx)
	v.TokensInput = uint64(input)
	v.TokensOutput = uint64(output)
	v.Agents = []LoopAgentState{}
	if json.Unmarshal([]byte(agents), &v.Agents) != nil {
		v.Agents = []LoopAgentState{}
	}
	if evaluation != nil && *evaluation != "" {
		var ev GoalLoopEvaluation
		if json.Unmarshal([]byte(*evaluation), &ev) == nil {
			v.Evaluation = &ev
		}
	}
	v.StartedAt, e = timestamp(started)
	if e != nil {
		return
	}
	v.FinishedAt, e = optionalTimestamp(finished)
	return
}
func (r *GoalLoopsRepo) Create(ctx context.Context, n NewGoalLoop) (GoalLoop, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	definition, e := sourceJSON(n.Definition)
	if e != nil {
		return GoalLoop{}, internal("serialize definition: " + e.Error())
	}
	limits, e := sourceJSON(n.Limits)
	if e != nil {
		return GoalLoop{}, internal("serialize limits: " + e.Error())
	}
	config, e := sourceJSON(n.Config)
	if e != nil {
		return GoalLoop{}, internal("serialize config: " + e.Error())
	}
	_, e = r.store.Writer.ExecContext(ctx, `INSERT INTO goal_loops(id,workspace_id,name,repo_path,definition_json,limits_json,config_json,status,phase,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,'draft','done',?,?,?)`, id, n.WorkspaceID, n.Name, n.RepoPath, string(definition), string(limits), string(config), n.CreatedBy, now, now)
	if e != nil {
		return GoalLoop{}, dbError("create goal loop", e)
	}
	return r.Get(ctx, id)
}
func (r *GoalLoopsRepo) Get(ctx context.Context, id string) (GoalLoop, error) {
	v, e := scanGoal(r.store.Reader.QueryRowContext(ctx, `SELECT `+goalColumns+` FROM goal_loops WHERE id=?`, id))
	return v, dbError("goal loop", e)
}
func (r *GoalLoopsRepo) loops(ctx context.Context, label, q string, args ...any) ([]GoalLoop, error) {
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []GoalLoop{}
	for rows.Next() {
		v, e := scanGoal(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, dbError(label, rows.Err())
}
func (r *GoalLoopsRepo) ListByWorkspace(ctx context.Context, id string) ([]GoalLoop, error) {
	return r.loops(ctx, "list goal loops", `SELECT `+goalColumns+` FROM goal_loops WHERE workspace_id=? ORDER BY created_at DESC`, id)
}
func (r *GoalLoopsRepo) ListRunning(ctx context.Context) ([]GoalLoop, error) {
	return r.loops(ctx, "list running goal loops", `SELECT `+goalColumns+` FROM goal_loops WHERE status IN('running','paused','blocked')`)
}
func (r *GoalLoopsRepo) iterations(ctx context.Context, q string, args ...any) ([]GoalLoopIteration, error) {
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError("goal loop iterations", e)
	}
	defer rows.Close()
	out := []GoalLoopIteration{}
	for rows.Next() {
		v, e := scanIteration(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, dbError("goal loop iterations", rows.Err())
}
func (r *GoalLoopsRepo) GetDetail(ctx context.Context, id string) (GoalLoopDetail, error) {
	v, e := r.Get(ctx, id)
	if e != nil {
		return GoalLoopDetail{}, e
	}
	iterations, e := r.iterations(ctx, `SELECT `+iterColumns+` FROM goal_loop_iterations WHERE loop_id=? ORDER BY idx`, id)
	return GoalLoopDetail{Loop: v, Iterations: iterations}, e
}
func (r *GoalLoopsRepo) GetDetailSummary(ctx context.Context, id string) (GoalLoopDetail, error) {
	v, e := r.Get(ctx, id)
	if e != nil {
		return GoalLoopDetail{}, e
	}
	iterations, e := r.iterations(ctx, `SELECT id,loop_id,workspace_id,idx,status,CASE WHEN idx=m.max_idx THEN plan ELSE '' END,agents_json,evaluation_json,CASE WHEN idx=m.max_idx THEN context_in ELSE '' END,CASE WHEN idx=m.max_idx THEN context_out ELSE '' END,tokens_input,tokens_output,cost_usd,started_at,finished_at FROM goal_loop_iterations,(SELECT MAX(idx) AS max_idx FROM goal_loop_iterations WHERE loop_id=?) AS m WHERE loop_id=? ORDER BY idx`, id, id)
	return GoalLoopDetail{Loop: v, Iterations: iterations}, e
}
func (r *GoalLoopsRepo) GetIteration(ctx context.Context, id string, idx uint32) (GoalLoopIteration, error) {
	v, e := scanIteration(r.store.Reader.QueryRowContext(ctx, `SELECT `+iterColumns+` FROM goal_loop_iterations WHERE loop_id=? AND idx=?`, id, idx))
	return v, dbError("goal loop iteration", e)
}
func (r *GoalLoopsRepo) UpdateRuntime(ctx context.Context, id string, status GoalLoopStatus, phase GoalLoopPhase, current, progress uint32) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET status=?,phase=?,current_iteration=?,progress_pct=?,updated_at=? WHERE id=?`, status, phase, current, progress, chronotime.Now().RFC3339(), id)
	return dbError("update goal-loop runtime", e)
}
func (r *GoalLoopsRepo) UpdateRunningRuntime(ctx context.Context, id string, phase GoalLoopPhase, current, progress uint32) (bool, error) {
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET phase=?,current_iteration=?,progress_pct=?,updated_at=? WHERE id=? AND status='running'`, phase, current, progress, chronotime.Now().RFC3339(), id)
	if e != nil {
		return false, dbError("update goal-loop runtime (running)", e)
	}
	n, e := res.RowsAffected()
	return n == 1, e
}
func (r *GoalLoopsRepo) SetPhase(ctx context.Context, id string, phase GoalLoopPhase) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET phase=?,updated_at=? WHERE id=?`, phase, chronotime.Now().RFC3339(), id)
	return dbError("set goal-loop phase", e)
}
func (r *GoalLoopsRepo) BumpIterationsStarted(ctx context.Context, id string) (uint32, error) {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET iterations_started=iterations_started+1,updated_at=? WHERE id=?`, chronotime.Now().RFC3339(), id)
	if e != nil {
		return 0, dbError("bump iterations_started", e)
	}
	var n int64
	e = r.store.Reader.QueryRowContext(ctx, `SELECT iterations_started FROM goal_loops WHERE id=?`, id).Scan(&n)
	return uint32(n), dbError("read iterations_started", e)
}
func (r *GoalLoopsRepo) SetContextDigest(ctx context.Context, id, digest string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET context_digest=?,updated_at=? WHERE id=?`, digest, chronotime.Now().RFC3339(), id)
	return dbError("set context digest", e)
}
func (r *GoalLoopsRepo) SetBranch(ctx context.Context, id, branch, tree, base string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET branch=?,worktree_path=?,base_commit=?,updated_at=? WHERE id=?`, branch, tree, base, chronotime.Now().RFC3339(), id)
	return dbError("set goal-loop branch", e)
}
func (r *GoalLoopsRepo) UpdateSettings(ctx context.Context, id string, name *string, limits *GoalLoopLimits, config *GoalLoopConfig) error {
	var l, c *string
	if limits != nil {
		b, e := sourceJSON(limits)
		if e != nil {
			return internal("serialize limits: " + e.Error())
		}
		s := string(b)
		l = &s
	}
	if config != nil {
		b, e := sourceJSON(config)
		if e != nil {
			return internal("serialize config: " + e.Error())
		}
		s := string(b)
		c = &s
	}
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET name=COALESCE(?,name),limits_json=COALESCE(?,limits_json),config_json=COALESCE(?,config_json),updated_at=? WHERE id=?`, name, l, c, chronotime.Now().RFC3339(), id)
	return dbError("update goal-loop settings", e)
}
func (r *GoalLoopsRepo) SetLimits(ctx context.Context, id string, limits GoalLoopLimits) error {
	raw, e := sourceJSON(limits)
	if e != nil {
		return internal("serialize limits: " + e.Error())
	}
	_, e = r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET limits_json=?,updated_at=? WHERE id=?`, string(raw), chronotime.Now().RFC3339(), id)
	return dbError("set goal-loop limits", e)
}
func (r *GoalLoopsRepo) Finalize(ctx context.Context, id string, status GoalLoopStatus, summary, failure *string) error {
	now := chronotime.Now().RFC3339()
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET status=?,phase='done',summary=?,error=?,elapsed_secs=elapsed_secs+COALESCE(MAX(0,CAST(ROUND((julianday(?)-julianday(run_started_at))*86400) AS INTEGER)),0),run_started_at=NULL,finished_at=?,updated_at=? WHERE id=?`, status, summary, failure, now, now, now, id)
	return dbError("finalize goal loop", e)
}
func (r *GoalLoopsRepo) PauseRunning(ctx context.Context, id string) (bool, error) {
	now := chronotime.Now().RFC3339()
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET status='paused',elapsed_secs=elapsed_secs+COALESCE(MAX(0,CAST(ROUND((julianday(?)-julianday(run_started_at))*86400) AS INTEGER)),0),run_started_at=NULL,updated_at=? WHERE id=? AND status='running'`, now, now, id)
	if e != nil {
		return false, dbError("pause goal loop", e)
	}
	n, e := res.RowsAffected()
	return n > 0, e
}
func (r *GoalLoopsRepo) MarkRunning(ctx context.Context, id string, started chronotime.Time) (bool, error) {
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET status='running',run_started_at=?,finished_at=NULL,error=NULL,updated_at=? WHERE id=? AND status IN('draft','running','paused','blocked')`, started.RFC3339(), chronotime.Now().RFC3339(), id)
	if e != nil {
		return false, dbError("mark goal loop running", e)
	}
	n, e := res.RowsAffected()
	return n > 0, e
}
func (r *GoalLoopsRepo) AddIteration(ctx context.Context, id, workspace string, idx uint32, contextIn string, executors []GoalLoopAgentCfg) (GoalLoopIteration, error) {
	agents := []LoopAgentState{}
	for _, e := range executors {
		agents = append(agents, LoopAgentState{Name: e.Name, Provider: e.Provider, Model: e.Model, Status: "pending"})
	}
	raw, e := sourceJSON(agents)
	if e != nil {
		return GoalLoopIteration{}, internal("serialize agents: " + e.Error())
	}
	iterID := core.NewID()
	_, e = r.store.Writer.ExecContext(ctx, `INSERT INTO goal_loop_iterations(id,loop_id,workspace_id,idx,status,agents_json,context_in,started_at) VALUES(?,?,?,?,'planning',?,?,?)`, iterID, id, workspace, idx, string(raw), contextIn, chronotime.Now().RFC3339())
	if e != nil {
		return GoalLoopIteration{}, dbError("add goal-loop iteration", e)
	}
	v, e := scanIteration(r.store.Reader.QueryRowContext(ctx, `SELECT `+iterColumns+` FROM goal_loop_iterations WHERE id=?`, iterID))
	return v, dbError("goal loop iteration", e)
}
func (r *GoalLoopsRepo) UpdateIterationStatus(ctx context.Context, id, status string, finished bool) error {
	var end *string
	if finished {
		now := chronotime.Now().RFC3339()
		end = &now
	}
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loop_iterations SET status=?,finished_at=COALESCE(?,finished_at) WHERE id=?`, status, end, id)
	return dbError("update iteration status", e)
}
func (r *GoalLoopsRepo) SetIterPlan(ctx context.Context, id, plan string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loop_iterations SET plan=? WHERE id=?`, plan, id)
	return dbError("set iteration plan", e)
}
func (r *GoalLoopsRepo) SetIterAgentAt(ctx context.Context, id string, index uint, agent LoopAgentState) error {
	raw, e := sourceJSON(agent)
	if e != nil {
		return internal("serialize agent: " + e.Error())
	}
	_, e = r.store.Writer.ExecContext(ctx, `UPDATE goal_loop_iterations SET agents_json=json_replace(agents_json,?,json(?)) WHERE id=?`, fmt.Sprintf("$[%d]", index), string(raw), id)
	return dbError("set iteration agent", e)
}
func (r *GoalLoopsRepo) SetIterEvaluation(ctx context.Context, id string, evaluation GoalLoopEvaluation) error {
	raw, e := sourceJSON(evaluation)
	if e != nil {
		return internal("serialize evaluation: " + e.Error())
	}
	_, e = r.store.Writer.ExecContext(ctx, `UPDATE goal_loop_iterations SET evaluation_json=? WHERE id=?`, string(raw), id)
	return dbError("set iteration evaluation", e)
}
func (r *GoalLoopsRepo) SetIterContextOut(ctx context.Context, id, output string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE goal_loop_iterations SET context_out=? WHERE id=?`, output, id)
	return dbError("set iteration context_out", e)
}
func (r *GoalLoopsRepo) SetLedger(ctx context.Context, id string, ledger GoalLoopLedger) error {
	raw, e := sourceJSON(ledger)
	if e != nil {
		return internal(e.Error())
	}
	_, e = r.store.Writer.ExecContext(ctx, `UPDATE goal_loops SET ledger_json=?,updated_at=? WHERE id=?`, string(raw), chronotime.Now().RFC3339(), id)
	return dbError("set goal ledger", e)
}
func (r *GoalLoopsRepo) EditLedger(ctx context.Context, id string, edit func(*GoalLoopLedger) error) error {
	e := withWrite(ctx, r.store, "lock goal ledger", "commit goal ledger", func(tx *sql.Tx) error {
		var raw string
		e := tx.QueryRowContext(ctx, `SELECT ledger_json FROM goal_loops WHERE id=?`, id).Scan(&raw)
		if e != nil {
			return dbError("read goal ledger", e)
		}
		var ledger GoalLoopLedger
		if e = json.Unmarshal([]byte(raw), &ledger); e != nil {
			return internal(e.Error())
		}
		if e = edit(&ledger); e != nil {
			return e
		}
		b, e := sourceJSON(ledger)
		if e != nil {
			return internal(e.Error())
		}
		_, e = tx.ExecContext(ctx, `UPDATE goal_loops SET ledger_json=?,updated_at=? WHERE id=?`, string(b), chronotime.Now().RFC3339(), id)
		return dbError("edit goal ledger", e)
	})
	return dbError("goal ledger transaction", e)
}
func (r *GoalLoopsRepo) AppendIterAgent(ctx context.Context, id string, agent LoopAgentState) (uint, error) {
	raw, e := sourceJSON(agent)
	if e != nil {
		return 0, internal(e.Error())
	}
	var n int64
	e = r.store.Writer.QueryRowContext(ctx, `UPDATE goal_loop_iterations SET agents_json=json_insert(agents_json,'$[#]',json(?)) WHERE id=? RETURNING json_array_length(agents_json)`, string(raw), id).Scan(&n)
	return uint(n) - 1, dbError("append goal role", e)
}
func (r *GoalLoopsRepo) Delete(ctx context.Context, id string) error {
	_, e := r.store.Writer.ExecContext(ctx, `DELETE FROM goal_loop_iterations WHERE loop_id=?`, id)
	if e != nil {
		return dbError("delete goal-loop iterations", e)
	}
	_, e = r.store.Writer.ExecContext(ctx, `DELETE FROM goal_loops WHERE id=?`, id)
	return dbError("delete goal loop", e)
}
func (r *GoalLoopsRepo) FailRunning(ctx context.Context, failure string) ([]GoalLoop, error) {
	loops, e := r.ListRunning(ctx)
	if e != nil {
		return nil, e
	}
	owned := []GoalLoop{}
	for _, v := range loops {
		if v.Status != GoalPaused || v.RunStartedAt != nil {
			owned = append(owned, v)
		}
	}
	if len(owned) == 0 {
		return owned, nil
	}
	now := chronotime.Now().RFC3339()
	for _, v := range owned {
		elapsed := uint64(0)
		if v.RunStartedAt != nil {
			elapsed = InterruptedWindowSecs(*v.RunStartedAt, v.UpdatedAt, chronotime.Now())
		}
		e = withWrite(ctx, r.store, "begin goal-loop boot sweep", "commit goal-loop boot sweep", func(tx *sql.Tx) error {
			_, e := tx.ExecContext(ctx, `UPDATE goal_loops SET status=CASE WHEN status='blocked' THEN 'blocked' ELSE 'paused' END,error=?,phase='done',elapsed_secs=elapsed_secs+?,run_started_at=NULL,finished_at=?,updated_at=? WHERE id=?`, failure, int64(elapsed), now, now, v.ID)
			if e != nil {
				return dbError("fail running goal loop", e)
			}
			_, e = tx.ExecContext(ctx, `UPDATE goal_loop_iterations SET status='error',finished_at=COALESCE(finished_at,?) WHERE loop_id=? AND status NOT IN('done','error')`, now, v.ID)
			return dbError("fail running goal-loop iterations", e)
		})
		if e != nil {
			return nil, dbError("goal-loop boot sweep", e)
		}
	}
	return owned, nil
}
