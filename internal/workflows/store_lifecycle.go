package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
)

const WorkflowDeletedNote = "workflow deleted – task paused"

func (s *Store) Delete(ctx context.Context, id string) error {
	e := s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `DELETE FROM workflows WHERE id=? AND NOT EXISTS(SELECT 1 FROM workflow_runs WHERE workflow_id=? AND status IN ('pending','running'))`, id, id)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n == 0 {
			var live int64
			if e = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM workflow_runs WHERE workflow_id=? AND status IN ('pending','running')", id).Scan(&live); e != nil {
				return e
			}
			if live > 0 {
				return conflict(fmt.Sprintf("this workflow has %d active run(s) — cancel them before deleting it", live))
			}
			return nil
		}
		rows, e := tx.QueryContext(ctx, "SELECT id,workspace_id FROM scheduled_tasks WHERE workflow_id=? AND enabled=1", id)
		if e != nil {
			return e
		}
		type task struct{ id, ws string }
		tasks := []task{}
		for rows.Next() {
			var t task
			if e = rows.Scan(&t.id, &t.ws); e != nil {
				rows.Close()
				return e
			}
			tasks = append(tasks, t)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		now := chronotime.Now().RFC3339()
		for _, t := range tasks {
			if _, e = tx.ExecContext(ctx, `INSERT INTO scheduled_task_runs(id,task_id,workspace_id,status,trigger,started_at,finished_at,summary,delivered,error,created_at) VALUES(?,?,?,'error','schedule',?,?,?,0,?,?)`, core.NewID(), t.id, t.ws, now, now, WorkflowDeletedNote, WorkflowDeletedNote, now); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, "UPDATE scheduled_tasks SET enabled=0,last_status='error',admission_generation=admission_generation+1,updated_at=? WHERE workflow_id=? AND enabled=1", now, id)
		return e
	})
	if _, ok := e.(interface{ Code() string }); ok {
		return e
	}
	return dbError("delete workflow", e)
}
func (s *Store) queryIDs(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, e := s.db.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return nil, e
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
func (s *Store) QueuedRunIDs(ctx context.Context) ([]string, error) {
	return s.queryIDs(ctx, "SELECT id FROM workflow_runs WHERE status='pending' AND nodes_json='[]' ORDER BY started_at ASC,id ASC")
}
func (s *Store) ListActiveRunIDsGlobal(ctx context.Context) ([]string, error) {
	return s.queryIDs(ctx, "SELECT id FROM workflow_runs WHERE status IN ('pending','running') ORDER BY started_at DESC")
}
func (s *Store) RecentRunIDs(ctx context.Context, id string, limit int64) ([]string, error) {
	return s.queryIDs(ctx, "SELECT id FROM workflow_runs WHERE workflow_id=? ORDER BY started_at DESC LIMIT ?", id, limit)
}
func (s *Store) HasActiveRun(ctx context.Context, id string) (bool, error) {
	var found bool
	e := s.db.Reader.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM workflow_runs WHERE workflow_id=? AND status IN ('pending','running'))", id).Scan(&found)
	return found, e
}
func (s *Store) RunStatus(ctx context.Context, id string) (*RunStatus, bool, error) {
	var st string
	var waiting bool
	e := s.db.Reader.QueryRowContext(ctx, "SELECT status,COALESCE(waiting_approval,0) FROM workflow_runs WHERE id=?", id).Scan(&st, &waiting)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, false, nil
	}
	if e != nil {
		return nil, false, e
	}
	v := RunStatus(st)
	switch v {
	case RunPending, RunRunning, RunSuccess, RunError, RunCanceled:
		return &v, waiting, nil
	}
	return nil, false, nil
}
func (s *Store) IsCanceled(ctx context.Context, id string) bool {
	status, _, e := s.RunStatus(ctx, id)
	return e == nil && (status == nil || *status == RunCanceled)
}

type InterruptedRun struct {
	Run       WorkflowRun
	ScopeJSON *string
}

func (s *Store) InterruptedRuns(ctx context.Context) ([]InterruptedRun, error) {
	rows, e := s.db.Reader.QueryContext(ctx, "SELECT "+runColumns+",resume_scope_json FROM workflow_runs WHERE status='running' OR (status='pending' AND nodes_json!='[]') ORDER BY started_at ASC,id ASC")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []InterruptedRun{}
	for rows.Next() {
		var scope *string
		v, e := scanRun(&appendScanner{row: rows, extra: &scope})
		if e != nil {
			return nil, e
		}
		out = append(out, InterruptedRun{v, scope})
	}
	return out, rows.Err()
}

type appendScanner struct {
	row   rowScanner
	extra any
}

func (s *appendScanner) Scan(args ...any) error { return s.row.Scan(append(args, s.extra)...) }
func (s *Store) PrepareResume(ctx context.Context, id string, nodes []NodeRunState, scope string, countAttempt bool) (rev int64, e error) {
	if nodes == nil {
		nodes = []NodeRunState{}
	}
	raw, e := wire(nodes)
	if e != nil {
		return
	}
	delta := 0
	if countAttempt {
		delta = 1
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `UPDATE workflow_runs SET status='pending',nodes_json=?,progress_json=NULL,resume_scope_json=?,interrupted_at=?,resume_attempts=resume_attempts+?,error=NULL,finished_at=NULL,waiting_approval=0,approval_node_id=NULL,rev=rev+1 WHERE id=? RETURNING rev`, raw, scope, chronotime.Now().RFC3339(), delta, id).Scan(&rev)
	})
	return rev, dbError("prepare resume", e)
}
func (s *Store) SetRunResumeScope(ctx context.Context, id string, scope *string) error {
	return s.exec(ctx, "set run resume scope", "UPDATE workflow_runs SET resume_scope_json=? WHERE id=?", scope, id)
}
func (s *Store) SetRunVersion(ctx context.Context, id string, version int64) error {
	return s.exec(ctx, "set run version", "UPDATE workflow_runs SET workflow_version=COALESCE(workflow_version,?) WHERE id=?", version, id)
}
func (s *Store) SetRunProofPack(ctx context.Context, id, proof string) error {
	return s.exec(ctx, "set run proof pack", "UPDATE workflow_runs SET proof_pack_id=? WHERE id=?", proof, id)
}
func (s *Store) exec(ctx context.Context, op, q string, args ...any) error {
	e := s.db.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.ExecContext(ctx, q, args...); return e })
	return dbError(op, e)
}
func (s *Store) RunInput(ctx context.Context, id string) (json.RawMessage, error) {
	var raw string
	e := s.db.Reader.QueryRowContext(ctx, "SELECT input_json FROM workflow_runs WHERE id=?", id).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return json.RawMessage(`null`), nil
	}
	if e != nil {
		return nil, e
	}
	v, e := valueWire([]byte(raw))
	if e != nil {
		v = "null"
	}
	return json.RawMessage(v), nil
}
func (s *Store) RunCreatedBy(ctx context.Context, id string) (*string, error) {
	var actor *string
	e := s.db.Reader.QueryRowContext(ctx, "SELECT created_by FROM workflow_runs WHERE id=?", id).Scan(&actor)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	return actor, e
}
func (s *Store) RunActingUser(ctx context.Context, id string) (*string, error) {
	var actor string
	e := s.db.Reader.QueryRowContext(ctx, `SELECT who FROM (SELECT v.created_by AS who,v.created_at AS at FROM workflow_runs r JOIN workflow_versions v ON v.workflow_id=r.workflow_id AND v.version=r.workflow_version WHERE r.id=? UNION ALL SELECT t.updated_by AS who,t.updated_by_at AS at FROM workflow_runs r JOIN workflow_triggers t ON t.workflow_id=r.workflow_id WHERE r.id=? AND t.updated_by_at IS NOT NULL) WHERE who IS NOT NULL AND TRIM(who)<>'' ORDER BY at DESC LIMIT 1`, id, id).Scan(&actor)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	return &actor, e
}
func (s *Store) FindActiveRunForChat(ctx context.Context, workspace, channel, chat string, thread *string) (*string, error) {
	var id string
	e := s.db.Reader.QueryRowContext(ctx, `SELECT id FROM workflow_runs WHERE status IN ('pending','running') AND json_valid(input_json) AND json_extract(input_json,'$.channel')=? AND json_extract(input_json,'$.chat')=? AND (json_extract(input_json,'$.origin_workspace_id')=? OR workspace_id=?) ORDER BY (json_extract(input_json,'$.thread') IS ?) DESC,started_at DESC LIMIT 1`, channel, chat, workspace, workspace, thread).Scan(&id)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	return &id, e
}
func (s *Store) FailInterruptedRuns(ctx context.Context, reason string) (n int64, e error) {
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE workflow_runs SET status='error',error=?,finished_at=COALESCE(finished_at,?),resume_scope_json=NULL,rev=rev+1 WHERE status='running' OR (status='pending' AND nodes_json!='[]')`, reason, chronotime.Now().RFC3339())
		if e == nil {
			n, e = res.RowsAffected()
		}
		return e
	})
	return
}
