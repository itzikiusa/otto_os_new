package workflows

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

func (s *Store) Checkpoint(ctx context.Context, runID, nodeID string) (*WorkflowCheckpoint, error) {
	var raw string
	e := s.db.Reader.QueryRowContext(ctx, "SELECT checkpoint_json FROM workflow_checkpoints WHERE run_id=? AND node_id=?", runID, nodeID).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("read loop checkpoint", e)
	}
	cp, failure := ParseWorkflowCheckpoint([]byte(raw))
	if failure != nil {
		return nil, dbError("invalid loop checkpoint", statePlainError(failure))
	}
	return &cp, nil
}
func (s *Store) Checkpoints(ctx context.Context, id string) ([]WorkflowCheckpoint, error) {
	rows, e := s.db.Reader.QueryContext(ctx, "SELECT checkpoint_json FROM workflow_checkpoints WHERE run_id=? ORDER BY node_id", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []WorkflowCheckpoint{}
	for rows.Next() {
		var raw string
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		c, failure := ParseWorkflowCheckpoint([]byte(raw))
		if failure != nil {
			return nil, dbError("invalid loop checkpoint", statePlainError(failure))
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
func (s *Store) SaveCheckpoint(ctx context.Context, runID string, cp WorkflowCheckpoint) error {
	raw, e := wire(cp)
	if e != nil {
		return e
	}
	projection, e := checkpointProjection(cp)
	if e != nil {
		return e
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO workflow_checkpoints(run_id,node_id,checkpoint_json) VALUES(?,?,?) ON CONFLICT(run_id,node_id) DO UPDATE SET checkpoint_json=excluded.checkpoint_json`, runID, cp.NodeID, raw)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, "UPDATE workflow_checkpoints SET summary_json=? WHERE run_id=? AND node_id=?", projection, runID, cp.NodeID)
		return e
	})
	return dbError("save loop checkpoint", e)
}
func (s *Store) PrepareRetry(ctx context.Context, id string, nodeIDs []string, replay bool, scope RunScope) error {
	return s.prepareRetry(ctx, id, nodeIDs, replay, scope, nil)
}

func (s *Store) prepareRetry(ctx context.Context, id string, nodeIDs []string, replay bool, scope RunScope, expectedRev *int64) error {
	raw, e := wire(scope)
	if e != nil {
		return e
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE workflow_runs SET status='pending',finished_at=NULL,error=NULL,resume_scope_json=?,waiting_approval=0,approval_node_id=NULL,resume_attempts=0,overview_json=CASE WHEN hold_json IS NULL THEN overview_json ELSE NULL END,attention=CASE WHEN hold_json IS NULL THEN attention ELSE 0 END,hold_json=NULL,rev=rev+1,checkpoint_generation=checkpoint_generation+1 WHERE id=? AND status IN ('success','error','canceled') AND (? IS NULL OR rev=?)`, raw, id, expectedRev, expectedRev)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n == 0 {
			if expectedRev != nil {
				return conflict("run changed while planning the retry — reload it and try again")
			}
			return conflict("run is still active")
		}
		return resetRunCheckpoints(ctx, tx, id, nodeIDs, replay)
	})
	if _, ok := e.(interface{ Code() string }); ok {
		return e
	}
	return dbError("prepare workflow retry", e)
}

func resetRunCheckpoints(ctx context.Context, tx *sql.Tx, id string, nodeIDs []string, replay bool) error {
	rows, e := tx.QueryContext(ctx, "SELECT checkpoint_json FROM workflow_checkpoints WHERE run_id=?", id)
	if e != nil {
		return e
	}
	cps := []WorkflowCheckpoint{}
	for rows.Next() {
		var raw string
		if e = rows.Scan(&raw); e != nil {
			rows.Close()
			return e
		}
		cp, failure := ParseWorkflowCheckpoint([]byte(raw))
		if failure != nil {
			rows.Close()
			return statePlainError(failure)
		}
		cps = append(cps, cp)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, cp := range cps {
		selected := false
		for _, node := range nodeIDs {
			if cp.NodeID == node || strings.HasPrefix(cp.NodeID, node+"#") {
				selected = true
			}
		}
		if !selected {
			continue
		}
		if replay {
			if _, e = tx.ExecContext(ctx, "DELETE FROM workflow_checkpoints WHERE run_id=? AND node_id=?", id, cp.NodeID); e != nil {
				return e
			}
		} else if cp.Status == NodeError || cp.Status == NodeRunning {
			cp.Status = NodePending
			cp.Attempts = 0
			cp.Error = nil
			b, e := wire(cp)
			if e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, "UPDATE workflow_checkpoints SET checkpoint_json=? WHERE run_id=? AND node_id=?", b, id, cp.NodeID); e != nil {
				return e
			}
			p, e := checkpointProjection(cp)
			if e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, "UPDATE workflow_checkpoints SET summary_json=? WHERE run_id=? AND node_id=?", p, id, cp.NodeID); e != nil {
				return e
			}
		}
	}
	return nil
}
