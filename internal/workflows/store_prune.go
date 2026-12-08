package workflows

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"strings"
	"time"
)

// PruneRuns scans only terminal history, then rechecks terminal ownership in
// 100-row transactions. It returns file-cleanup identities; it deletes no files.
func (s *Store) PruneRuns(ctx context.Context, keep, olderThanDays int64) ([]string, error) {
	delta, e := chronotime.DeltaDays(-max(1, olderThanDays))
	if e != nil {
		return nil, e
	}
	cutoff, e := chronotime.Now().CheckedAdd(delta)
	if e != nil {
		return nil, e
	}
	ids, e := s.queryIDs(ctx, `SELECT id FROM (SELECT r.id,r.started_at,r.proof_pack_id,ROW_NUMBER() OVER(PARTITION BY r.workflow_id ORDER BY r.started_at DESC,r.id DESC) AS rn FROM workflow_runs r WHERE r.status IN ('success','error','canceled') AND COALESCE(r.waiting_approval,0)=0) t WHERE t.rn>? AND t.started_at<? AND t.proof_pack_id IS NULL AND NOT EXISTS(SELECT 1 FROM proof_packs p WHERE p.work_item_kind='workflow_run' AND p.work_item_id=t.id) AND NOT EXISTS(SELECT 1 FROM scheduled_task_runs s WHERE s.workflow_run_id=t.id)`, max(1, keep), cutoff.RFC3339())
	if e != nil {
		return nil, e
	}
	deleted := []string{}
	for start := 0; start < len(ids); start += 100 {
		batch := ids[start:min(start+100, len(ids))]
		marks := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		gone := []string{}
		e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
			rows, e := tx.QueryContext(ctx, "DELETE FROM workflow_runs WHERE id IN ("+marks+") AND status IN ('success','error','canceled') RETURNING id", args...)
			if e != nil {
				return e
			}
			for rows.Next() {
				var id string
				if e = rows.Scan(&id); e != nil {
					rows.Close()
					return e
				}
				gone = append(gone, id)
			}
			e = rows.Err()
			rows.Close()
			if e != nil {
				return e
			}
			if len(gone) > 0 {
				args := make([]any, len(gone))
				for i, id := range gone {
					args[i] = id
				}
				marks := strings.TrimSuffix(strings.Repeat("?,", len(gone)), ",")
				_, e = tx.ExecContext(ctx, "DELETE FROM workflow_checkpoints WHERE run_id IN ("+marks+")", args...)
			}
			return e
		})
		if e != nil {
			return nil, e
		}
		deleted = append(deleted, gone...)
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return deleted, nil
}
func (s *Store) ReopenRun(ctx context.Context, id string) error {
	e := s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE workflow_runs SET status='pending',finished_at=NULL,error=NULL,waiting_approval=0,approval_node_id=NULL,resume_attempts=0,rev=rev+1,checkpoint_generation=checkpoint_generation+1 WHERE id=? AND status IN ('success','error','canceled')`, id)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e == nil && n == 0 {
			return conflict("run is still active")
		}
		return e
	})
	if _, ok := e.(interface{ Code() string }); ok {
		return e
	}
	return dbError("reopen run", e)
}
func (s *Store) Update(ctx context.Context, id string, request UpdateRequest) (Workflow, error) {
	return s.Publish(ctx, id, PublishPatch{Name: request.Name, Description: request.Description, Instructions: request.Instructions, Graph: request.Graph, OnRestart: request.OnRestart, ExpectedVersion: request.ExpectedVersion, Note: "edited"})
}
