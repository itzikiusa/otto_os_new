package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/workflows"
)

// AdmitWorkflowHandoff commits the parent-child link before an engine can
// execute the child. A busy workflow is the source's nil/skipped result.
func (r *ScheduledTasksRepo) AdmitWorkflowHandoff(ctx context.Context, runID, workflowID, workspaceID string, input json.RawMessage) (child *workflows.WorkflowRun, e error) {
	e = withWrite(ctx, r.store, "begin scheduled workflow handoff", "commit scheduled workflow handoff", func(tx *sql.Tx) error {
		var eligible bool
		e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM scheduled_task_runs WHERE id=? AND workspace_id=? AND status='running' AND workflow_run_id IS NULL)`, runID, workspaceID).Scan(&eligible)
		if e != nil {
			return dbError("check scheduled workflow parent", e)
		}
		if !eligible {
			return core.Error{Kind: core.Conflict, Detail: "scheduled run is stopped or already handed off"}
		}
		var busy bool
		e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_runs WHERE workflow_id=? AND status IN('pending','running'))`, workflowID).Scan(&busy)
		if e != nil {
			return dbError("check scheduled workflow overlap", e)
		}
		if busy {
			return nil
		}
		v, e := workflows.InsertRun(ctx, tx, workflowID, workspaceID, input, nil)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `UPDATE scheduled_task_runs SET workflow_run_id=? WHERE id=?`, v.ID, runID)
		if e != nil {
			return dbError("link scheduled workflow child", e)
		}
		child = &v
		return nil
	})
	if e != nil {
		return nil, dbError("scheduled workflow handoff", e)
	}
	return child, nil
}

// CancelHandoff shares the workflow cancellation CAS and announces only after
// its selected Store transaction commits. A failed write rolls back both rows.
func (r *ScheduledTasksRepo) CancelHandoff(ctx context.Context, id string) (run ScheduledTaskRun, e error) {
	var announce *string
	e = withWrite(ctx, r.store, "begin scheduled workflow cancellation", "commit scheduled workflow cancellation", func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `UPDATE scheduled_task_runs SET status='canceled',finished_at=? WHERE id=? AND status='running'`, chronotime.Now().RFC3339(), id)
		if e != nil {
			return dbError("fence scheduled workflow parent", e)
		}
		run, e = scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM scheduled_task_runs WHERE id=?`, id))
		if e != nil {
			return dbError("read canceled scheduled run", e)
		}
		if run.Status == "canceled" && run.WorkflowRunID != nil {
			rev, e := workflows.CancelInTransaction(ctx, tx, *run.WorkflowRunID)
			if e != nil {
				return e
			}
			if rev != nil {
				announce = run.WorkflowRunID
			}
		}
		return nil
	})
	if e != nil {
		return ScheduledTaskRun{}, dbError("scheduled workflow cancellation", e)
	}
	if announce != nil {
		workflows.NewStore(r.store).AnnounceCancel(*announce)
	}
	return run, nil
}
