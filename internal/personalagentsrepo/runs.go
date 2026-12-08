package personalagentsrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/core"
	"strings"
)

const FeedSummaryChars = 280
const StoppedBeforeSession = "stopped before the session started"
const proactiveSpendsBudget = `NOT (status = 'error' AND session_id IS NULL AND error IS ?)`
const runColumns = `id,agent_id,schedule_id,workspace_id,status,trigger,started_at,finished_at,summary,report_path,report_rel,delivered,delivery_error,error,session_id,report_hash,attempts,skipped_delivery,mode,goal_id,read_only,created_at`
const feedRunColumns = `id,agent_id,schedule_id,workspace_id,status,trigger,started_at,finished_at,substr(summary,1,281) AS summary,report_path,report_rel,delivered,delivery_error,error,session_id,report_hash,attempts,skipped_delivery,mode,goal_id,read_only,created_at`

func scanRun(row scanner) (PersonalAgentRun, error) {
	var r PersonalAgentRun
	var delivered, skipped, readonly int64
	e := row.Scan(txt(&r.ID), txt(&r.AgentID), opt(&r.ScheduleID), txt(&r.WorkspaceID), txt(&r.Status), txt(&r.Trigger), txt(&r.StartedAt), opt(&r.FinishedAt), txt(&r.Summary), opt(&r.ReportPath), opt(&r.ReportRel), integer{&delivered}, opt(&r.DeliveryError), opt(&r.Error), opt(&r.SessionID), opt(&r.ReportHash), integer{&r.Attempts}, integer{&skipped}, fallbackText{&r.Mode, "directed"}, fallbackOptional{&r.GoalID}, fallbackInteger{&readonly}, txt(&r.CreatedAt))
	r.Delivered = delivered != 0
	r.SkippedDelivery = skipped != 0
	r.ReadOnly = readonly != 0
	return r, e
}
func (r *Repo) write(ctx context.Context, begin, commit string, f func(*sql.Tx) error) error {
	entered := false
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error { entered = true; return f(tx) })
	if e == nil {
		return nil
	}
	var ce core.Error
	if errors.As(e, &ce) {
		return e
	}
	if entered {
		return dbError(commit, e)
	}
	return dbError(begin, e)
}
func insertRun(ctx context.Context, tx *sql.Tx, id string, r NewAgentRun, mode string, readOnly bool, goalID *string) (PersonalAgentRun, error) {
	now := stamp()
	_, e := tx.ExecContext(ctx, `INSERT INTO personal_agent_runs(id,agent_id,schedule_id,workspace_id,status,trigger,started_at,summary,delivered,created_at,mode,read_only,goal_id)VALUES(?,?,?,?,'running',?,?,'',0,?,?,?,?)`, id, r.AgentID, r.ScheduleID, r.WorkspaceID, r.Trigger, now, now, mode, readOnly, goalID)
	if e != nil {
		return PersonalAgentRun{}, dbError("create personal agent run", e)
	}
	out, e := scanRun(tx.QueryRowContext(ctx, "SELECT "+runColumns+" FROM personal_agent_runs WHERE id=?", id))
	return out, dbError("read admitted personal agent run", e)
}
func (r *Repo) CreateRun(ctx context.Context, in NewAgentRun) (PersonalAgentRun, error) {
	return r.CreateRunConfigured(ctx, core.NewID(), in, "directed", false, nil)
}
func (r *Repo) CreateRunConfigured(ctx context.Context, id string, in NewAgentRun, mode string, readOnly bool, goalID *string) (PersonalAgentRun, error) {
	var out PersonalAgentRun
	e := r.write(ctx, "begin personal agent run", "commit personal agent run", func(tx *sql.Tx) error {
		var e error
		out, e = insertRun(ctx, tx, id, in, mode, readOnly, goalID)
		return e
	})
	return out, e
}
func (r *Repo) GetRun(ctx context.Context, id string) (PersonalAgentRun, error) {
	out, e := scanRun(r.store.Reader.QueryRowContext(ctx, "SELECT "+runColumns+" FROM personal_agent_runs WHERE id=?", id))
	return out, dbError("personal agent run not found", e)
}
func (r *Repo) FinishRunIfRunning(ctx context.Context, id string, f FinishAgentRun) (bool, error) {
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agent_runs SET status=?,summary=?,report_path=?,report_rel=?,delivered=?,delivery_error=?,error=?,session_id=COALESCE(?,session_id),report_hash=?,attempts=?,skipped_delivery=?,finished_at=? WHERE id=? AND status='running'`, f.Status, f.Summary, f.ReportPath, f.ReportRel, f.Delivered, f.DeliveryError, f.Error, f.SessionID, f.ReportHash, max(f.Attempts, 1), f.SkippedDelivery, stamp(), id)
	if e != nil {
		return false, dbError("finish personal agent run", e)
	}
	n, e := res.RowsAffected()
	return n == 1, dbError("finish personal agent run", e)
}
func (r *Repo) FinishRun(ctx context.Context, id string, f FinishAgentRun) error {
	_, e := r.FinishRunIfRunning(ctx, id, f)
	return e
}
func (r *Repo) SetRunSession(ctx context.Context, id, sessionID string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agent_runs SET session_id=? WHERE id=?`, sessionID, id)
	return dbError("set personal agent run session", e)
}
func (r *Repo) SetRunMode(ctx context.Context, id, mode string, readOnly bool, goalID *string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agent_runs SET mode=?,read_only=?,goal_id=? WHERE id=?`, mode, readOnly, goalID, id)
	return dbError("set personal agent run mode", e)
}
func (r *Repo) RunningRun(ctx context.Context, id string) (*PersonalAgentRun, error) {
	out, e := scanRun(r.store.Reader.QueryRowContext(ctx, "SELECT "+feedRunColumns+" FROM personal_agent_runs WHERE agent_id=? AND status='running' ORDER BY started_at DESC LIMIT 1", id))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("running personal agent run", e)
	}
	return &out, nil
}
func (r *Repo) listRuns(ctx context.Context, id string, limit int64, feed bool) ([]PersonalAgentRun, error) {
	cols, label := runColumns, "list personal agent runs"
	if feed {
		cols, label = feedRunColumns, "list personal agent runs (feed)"
	}
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+cols+" FROM personal_agent_runs WHERE agent_id=? ORDER BY started_at DESC LIMIT ?", id, max(limit, 1))
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []PersonalAgentRun{}
	for rows.Next() {
		v, e := scanRun(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, v)
	}
	return out, dbError(label, rows.Err())
}
func (r *Repo) ListRuns(ctx context.Context, id string, limit int64) ([]PersonalAgentRun, error) {
	return r.listRuns(ctx, id, limit, false)
}
func (r *Repo) ListRunsForFeed(ctx context.Context, id string, limit int64) ([]PersonalAgentRun, error) {
	return r.listRuns(ctx, id, limit, true)
}
func (r *Repo) CountRunsSince(ctx context.Context, id, mode, since string) (int64, error) {
	var n int64
	e := r.store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM personal_agent_runs WHERE agent_id=? AND mode=? AND started_at>=?`, id, mode, since).Scan(integer{&n})
	return n, dbError("count personal agent runs", e)
}
func (r *Repo) CountProactiveRunsSince(ctx context.Context, ids []string, since string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	q := `SELECT agent_id,COUNT(*) FROM personal_agent_runs WHERE agent_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + `) AND mode='proactive' AND started_at>=? AND ` + proactiveSpendsBudget + ` GROUP BY agent_id`
	args := []any{}
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, since, StoppedBeforeSession)
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError("count proactive personal agent runs", e)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int64
		if e = rows.Scan(txt(&id), integer{&n}); e != nil {
			return nil, dbError("count proactive personal agent runs", e)
		}
		out[id] = n
	}
	return out, dbError("count proactive personal agent runs", rows.Err())
}
func (r *Repo) LastOKReportHash(ctx context.Context, id, exclude string) (*string, error) {
	var hash *string
	e := r.store.Reader.QueryRowContext(ctx, `SELECT CASE WHEN delivery_error IS NULL AND(delivered=1 OR skipped_delivery=1) THEN report_hash ELSE NULL END FROM personal_agent_runs WHERE agent_id=? AND status='ok' AND mode!='proactive' AND id!=? ORDER BY started_at DESC,id DESC LIMIT 1`, id, exclude).Scan(opt(&hash))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	return hash, dbError("last ok personal agent report hash", e)
}
func (r *Repo) PruneRuns(ctx context.Context, id string, keep int64) ([]string, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT id,report_path FROM personal_agent_runs WHERE agent_id=? ORDER BY started_at DESC LIMIT -1 OFFSET ?`, id, max(keep, 0))
	if e != nil {
		return nil, dbError("select prunable personal agent runs", e)
	}
	type entry struct {
		id   string
		path *string
	}
	entries := []entry{}
	for rows.Next() {
		var v entry
		if e = rows.Scan(txt(&v.id), opt(&v.path)); e != nil {
			rows.Close()
			return nil, dbError("select prunable personal agent runs", e)
		}
		entries = append(entries, v)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, dbError("select prunable personal agent runs", e)
	}
	out := []string{}
	for _, v := range entries {
		if v.path != nil {
			out = append(out, *v.path)
		}
		if _, e = r.store.Writer.ExecContext(ctx, `DELETE FROM personal_agent_runs WHERE id=?`, v.id); e != nil {
			return nil, dbError("prune personal agent run", e)
		}
	}
	return out, nil
}
func (r *Repo) ReapRunning(ctx context.Context) (uint64, error) {
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agent_runs SET status='error',error='interrupted by daemon restart',finished_at=? WHERE status='running'`, stamp())
	if e != nil {
		return 0, dbError("reap running personal agent runs", e)
	}
	n, e := res.RowsAffected()
	return uint64(n), dbError("reap running personal agent runs", e)
}
func (r *Repo) ResetAgent(ctx context.Context, id string) ([]string, error) {
	paths := []string{}
	e := r.write(ctx, "reset agent: begin", "reset agent: commit", func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT report_path FROM personal_agent_runs WHERE agent_id=? AND report_path IS NOT NULL`, id)
		if e != nil {
			return dbError("reset agent: runs", e)
		}
		for rows.Next() {
			var path string
			if e = rows.Scan(txt(&path)); e != nil {
				rows.Close()
				return dbError("reset agent: runs", e)
			}
			paths = append(paths, path)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return dbError("reset agent: runs", e)
		}
		for _, q := range []string{`DELETE FROM personal_agent_runs WHERE agent_id=?`, `DELETE FROM personal_agent_schedules WHERE agent_id=?`, `UPDATE personal_agents SET chat_session_id=NULL WHERE id=?`} {
			if _, e = tx.ExecContext(ctx, q, id); e != nil {
				return dbError("reset agent", e)
			}
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return paths, nil
}
