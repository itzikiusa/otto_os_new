package improve

import (
	"context"
	"database/sql"
)

func (r repository) listRuns(ctx context.Context, workspace string, limit int64) ([]run, error) {
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT "+runProjection+" FROM improvement_runs WHERE workspace_id=? ORDER BY started_at DESC LIMIT ?", workspace, limit)
	if err != nil {
		return nil, dbError("runs", err)
	}
	defer rows.Close()
	out := []run{}
	for rows.Next() {
		v, err := scanRun(rows, "runs")
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("runs", err)
	}
	return out, nil
}
func (r repository) hasRunning(ctx context.Context, workspace string) (bool, error) {
	var count int64
	err := r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM improvement_runs WHERE workspace_id=? AND status='running'", workspace).Scan(&count)
	if err != nil {
		return false, dbError("running count", err)
	}
	return count > 0, nil
}
func (r repository) failOrphanedRuns(ctx context.Context) (uint64, error) {
	var count int64
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE improvement_runs SET status='failed',error=COALESCE(error,'interrupted: the daemon restarted while this run was in progress'),finished_at=? WHERE status='running'`, timestamp())
		if err != nil {
			return err
		}
		count, err = result.RowsAffected()
		return err
	})
	if err != nil {
		return 0, dbError("fail orphaned runs", err)
	}
	return uint64(count), nil
}
func (r repository) listEditsByStatus(ctx context.Context, workspace string, status EditStatus) ([]editRow, error) {
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT "+editColumns+" FROM improvement_edits WHERE workspace_id=? AND status=? ORDER BY created_at DESC", workspace, string(status))
	if err != nil {
		return nil, dbError("edits", err)
	}
	defer rows.Close()
	out := []editRow{}
	for rows.Next() {
		v, err := scanEdit(rows, "edits")
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("edits", err)
	}
	return out, nil
}
func (e *Engine) GetRun(ctx context.Context, id string) (Run, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return Run{}, err
	}
	defer done()
	v, err := e.repo.getRun(ctx, id)
	return publicRun(v), err
}
func (e *Engine) ListRuns(ctx context.Context, workspace string, limit int64) ([]Run, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	rows, err := e.repo.listRuns(ctx, workspace, limit)
	if err != nil {
		return nil, err
	}
	out := []Run{}
	for _, r := range rows {
		out = append(out, publicRun(r))
	}
	return out, nil
}
func (e *Engine) HasRunning(ctx context.Context, workspace string) (bool, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return false, err
	}
	defer done()
	return e.repo.hasRunning(ctx, workspace)
}

// FailOrphanedRuns is an explicit boot operation. Construction alone never
// reclassifies a live run belonging to an existing owner.
func (e *Engine) FailOrphanedRuns(ctx context.Context) (uint64, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return 0, err
	}
	defer done()
	return e.repo.failOrphanedRuns(ctx)
}
func (e *Engine) ListEditsByRun(ctx context.Context, id string) ([]Edit, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	rows, err := e.repo.listEdits(ctx, id)
	if err != nil {
		return nil, err
	}
	out := []Edit{}
	for _, r := range rows {
		out = append(out, publicEdit(r))
	}
	return out, nil
}
func (e *Engine) ListEditsByStatus(ctx context.Context, workspace string, status EditStatus) ([]Edit, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	rows, err := e.repo.listEditsByStatus(ctx, workspace, status)
	if err != nil {
		return nil, err
	}
	out := []Edit{}
	for _, r := range rows {
		out = append(out, publicEdit(r))
	}
	return out, nil
}
