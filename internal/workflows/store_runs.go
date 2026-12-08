package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
)

const runColumns = "id,workflow_id,workspace_id,status,input_json,nodes_json,error,started_at,finished_at,rev,waiting_approval,approval_node_id,approved_by,created_by,approval_note,approved_at,workflow_version,proof_pack_id,resume_attempts,hold_json,overview_json"

func scanRun(row rowScanner) (v WorkflowRun, e error) {
	var status, input, nodes, started string
	var finished, approved, overview *string
	e = row.Scan(&v.ID, &v.WorkflowID, &v.WorkspaceID, &status, &input, &nodes, &v.Error, &started, &finished, &v.Rev, &v.WaitingApproval, &v.ApprovalNodeID, &v.ApprovedBy, &v.CreatedBy, &v.ApprovalNote, &approved, &v.WorkflowVersion, &v.ProofPackID, &v.ResumeAttempts, &v.holdSnapshot, &overview)
	if e != nil {
		return
	}
	if e = json.Unmarshal([]byte(`"`+status+`"`), &v.Status); e != nil {
		return v, core.Error{Kind: core.Internal, Detail: "bad run status"}
	}
	if !json.Valid([]byte(input)) {
		input = "null"
	}
	v.Input = json.RawMessage(input)
	parsedNodes, parseFailure := ParseNodeRunStates([]byte(nodes))
	if parseFailure != nil {
		return v, core.Error{Kind: core.Internal, Detail: "bad run nodes: " + parseFailure.Plain()}
	}
	v.Nodes = parsedNodes
	if v.Hold = pausedHold(v.Status, v.holdSnapshot); v.Hold != nil {
		v.Overview = pausedOverview(v.Rev, v.Hold, countRunSteps(nodes), historyOverview(overview, v.Rev))
	}
	v.StartedAt, e = chronotime.ParseRFC3339(started)
	if e != nil {
		return
	}
	if finished != nil {
		t, err := chronotime.ParseRFC3339(*finished)
		if err != nil {
			return v, err
		}
		v.FinishedAt = &t
	}
	if approved != nil {
		t, err := chronotime.ParseRFC3339(*approved)
		if err != nil {
			return v, err
		}
		v.ApprovedAt = &t
	}
	return
}
func insertRun(ctx context.Context, tx *sql.Tx, workflow, workspace string, input json.RawMessage, creator *string) (WorkflowRun, error) {
	return insertRunVersion(ctx, tx, workflow, workspace, input, creator, nil)
}
func insertRunVersion(ctx context.Context, tx *sql.Tx, workflow, workspace string, input json.RawMessage, creator *string, version *int64) (WorkflowRun, error) {
	id := core.NewID()
	raw, e := valueWire(input)
	if e != nil {
		return WorkflowRun{}, e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO workflow_runs(id,workflow_id,workspace_id,status,input_json,nodes_json,started_at,created_by,workflow_version) VALUES(?,?,?,'pending',?,'[]',?,?,COALESCE(?,(SELECT version FROM workflows WHERE id=?)))`, id, workflow, workspace, raw, chronotime.Now().RFC3339(), creator, version, workflow)
	if e != nil {
		return WorkflowRun{}, e
	}
	if _, e = tx.ExecContext(ctx, "UPDATE workflow_runs SET progress_json='[]' WHERE id=?", id); e != nil {
		return WorkflowRun{}, e
	}
	return scanRun(tx.QueryRowContext(ctx, "SELECT "+runColumns+" FROM workflow_runs WHERE id=?", id))
}
func (s *Store) CreateRun(ctx context.Context, workflow, workspace string, input json.RawMessage, creator *string) (v WorkflowRun, e error) {
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		var e error
		v, e = insertRun(ctx, tx, workflow, workspace, input, creator)
		return e
	})
	return v, dbError("create run", e)
}
func (s *Store) AdmitRunIfIdle(ctx context.Context, workflow, workspace string, input json.RawMessage, creator *string) (v *WorkflowRun, e error) {
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		var id string
		e := tx.QueryRowContext(ctx, "SELECT id FROM workflow_runs WHERE workflow_id=? AND status IN ('pending','running') LIMIT 1", workflow).Scan(&id)
		if e == nil {
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		r, e := insertRun(ctx, tx, workflow, workspace, input, creator)
		if e == nil {
			v = &r
		}
		return e
	})
	return v, dbError("idle workflow admission", e)
}
func (s *Store) GetRun(ctx context.Context, id string) (WorkflowRun, error) {
	v, e := scanRun(s.db.Reader.QueryRowContext(ctx, "SELECT "+runColumns+" FROM workflow_runs WHERE id=?", id))
	return v, dbError("workflow run "+id, e)
}
func (s *Store) ListRuns(ctx context.Context, id string) ([]WorkflowRun, error) {
	rows, e := s.db.Reader.QueryContext(ctx, "SELECT "+runColumns+" FROM workflow_runs WHERE workflow_id=? ORDER BY started_at DESC LIMIT 50", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []WorkflowRun{}
	for rows.Next() {
		v, e := scanRun(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Store) writeRun(ctx context.Context, id string, expected []RunStatus, status RunStatus, nodes []NodeRunState, errText *string, finished bool) (rev *int64, e error) {
	raw, projection, e := s.progressWrite(id, nodes)
	if e != nil {
		return nil, e
	}
	var end *string
	if finished {
		t := chronotime.Now().RFC3339()
		end = &t
	}
	args := []any{string(status), raw, projection, errText, end, end, end, end, id}
	guard := ""
	if expected != nil {
		if len(expected) == 0 {
			return nil, nil
		}
		marks := []string{}
		for _, v := range expected {
			marks = append(marks, "?")
			args = append(args, string(v))
		}
		guard = " AND status IN (" + strings.Join(marks, ",") + ")"
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		var v int64
		e := tx.QueryRowContext(ctx, `UPDATE workflow_runs SET status=?,nodes_json=?,progress_json=?,error=?,finished_at=COALESCE(?,finished_at),resume_scope_json=CASE WHEN ? IS NULL THEN resume_scope_json ELSE NULL END,waiting_approval=CASE WHEN ? IS NULL THEN waiting_approval ELSE 0 END,approval_node_id=CASE WHEN ? IS NULL THEN approval_node_id ELSE NULL END,rev=rev+1 WHERE id=?`+guard+` RETURNING rev`, args...).Scan(&v)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e == nil {
			rev = &v
		}
		return e
	})
	// Wake only after WithWrite has committed and the guarded write won.
	if e == nil && rev != nil && (status == RunSuccess || status == RunError || status == RunCanceled) {
		announceCompletion(s.db, id)
	}
	return rev, dbError("update run", e)
}
func (s *Store) UpdateRunIf(ctx context.Context, id string, expected []RunStatus, status RunStatus, nodes []NodeRunState, errText *string, finished bool) (*int64, error) {
	if expected == nil {
		expected = []RunStatus{}
	}
	return s.writeRun(ctx, id, expected, status, nodes, errText, finished)
}
func (s *Store) UpdateRun(ctx context.Context, id string, status RunStatus, nodes []NodeRunState, errText *string, finished bool) (int64, error) {
	rev, e := s.writeRun(ctx, id, nil, status, nodes, errText, finished)
	if e != nil {
		return 0, e
	}
	if rev == nil {
		return 0, core.Error{Kind: core.NotFound, Detail: "workflow run " + id}
	}
	return *rev, nil
}
func (s *Store) UpdateRunProgress(ctx context.Context, id string, nodes []NodeRunState) (rev int64, e error) {
	raw, projection, e := s.progressWrite(id, nodes)
	if e != nil {
		return
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "UPDATE workflow_runs SET nodes_json=?,progress_json=?,rev=rev+1 WHERE id=? RETURNING rev", raw, projection, id).Scan(&rev)
	})
	return rev, dbError("update run progress", e)
}
func cancelInTransaction(ctx context.Context, tx *sql.Tx, id string) (*int64, error) {
	var n int64
	e := tx.QueryRowContext(ctx, `UPDATE workflow_runs SET status='canceled',error='canceled',finished_at=?,resume_scope_json=NULL,waiting_approval=0,approval_node_id=NULL,rev=rev+1 WHERE id=? AND status IN ('pending','running') RETURNING rev`, chronotime.Now().RFC3339(), id).Scan(&n)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	return &n, nil
}
func (s *Store) RequestCancel(ctx context.Context, id string) (rev *int64, e error) {
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error { var e error; rev, e = cancelInTransaction(ctx, tx, id); return e })
	if e == nil && rev != nil {
		s.AnnounceCancel(id)
	}
	return rev, dbError("cancel run", e)
}

// A held run can remain resumable after reaching a terminal status.
func (s *Store) clearSettledRunHold(ctx context.Context, run WorkflowRun) (*int64, error) {
	var rev int64
	err := s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `UPDATE workflow_runs
			SET hold_json=NULL,overview_json=NULL,rev=rev+1
			WHERE id=? AND workspace_id=? AND status=? AND status IN ('success','error','canceled')
				AND hold_json IS NOT NULL
			RETURNING rev`, run.ID, run.WorkspaceID, run.Status).Scan(&rev)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError("clear run hold", err)
	}
	return &rev, nil
}

func (s *Store) RunScope(ctx context.Context, id string) (RunScope, error) {
	var raw *string
	e := s.db.Reader.QueryRowContext(ctx, "SELECT resume_scope_json FROM workflow_runs WHERE id=?", id).Scan(&raw)
	if e != nil {
		return RunScope{}, dbError("run scope", e)
	}
	if raw == nil {
		return RunScope{}, nil
	}
	v, pe := ParseRunScope([]byte(*raw))
	if pe != nil {
		return v, dbError("bad workflow run scope", pe)
	}
	return v, nil
}
