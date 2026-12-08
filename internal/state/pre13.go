package state

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
)

const rescue = "_otto_pre13_improvement_edits"
const editColumns = "id, run_id, workspace_id, target, target_ref, target_path, kind, risk, status, rationale, evidence_json, before_content, after_content, applied_at, actor, created_at"

// The rescue is committed independently BEFORE immutable migration0013 drops
// the parent and cascades into improvement_edits. It has deliberately no FK.
func preparePre13(ctx context.Context, d *sql.DB) error {
	tx, e := d.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	exists, e := tableExists(ctx, tx, rescue)
	if e != nil {
		return e
	}
	if exists {
		slog.Warn("unfinished pre13 rescue retained for restoration")
		return nil
	}
	exists, e = tableExists(ctx, tx, "_sqlx_migrations")
	if e != nil || !exists {
		return e
	}
	var applied bool
	if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM _sqlx_migrations WHERE version=13 AND success=1)").Scan(&applied); e != nil {
		return e
	}
	if applied {
		return nil
	}
	exists, e = tableExists(ctx, tx, "improvement_edits")
	if e != nil || !exists {
		return e
	}
	var n int
	if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM improvement_edits").Scan(&n); e != nil {
		return e
	}
	if n == 0 {
		return nil
	}
	if _, e = tx.ExecContext(ctx, "CREATE TABLE "+rescue+" AS SELECT "+editColumns+" FROM improvement_edits"); e != nil {
		return e
	}
	return tx.Commit()
}

// Verify parents and every column, even for IDs already present. An error leaves
// the committed rescue untouched and rolls back partial live inserts.
func restorePre13(ctx context.Context, d *sql.DB) error {
	tx, e := d.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	exists, e := tableExists(ctx, tx, rescue)
	if e != nil || !exists {
		return e
	}
	var applied bool
	if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM _sqlx_migrations WHERE version=13 AND success=1)").Scan(&applied); e != nil {
		return e
	}
	if !applied {
		return fmt.Errorf("migration0013 not applied")
	}
	var missing bool
	e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+rescue+" s LEFT JOIN improvement_runs r ON r.id=s.run_id LEFT JOIN workspaces w ON w.id=s.workspace_id WHERE r.id IS NULL OR w.id IS NULL)").Scan(&missing)
	if e != nil {
		return e
	}
	if missing {
		return fmt.Errorf("preserved edits have missing run or workspace")
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO improvement_edits ("+editColumns+") SELECT "+editColumns+" FROM "+rescue+" s WHERE NOT EXISTS(SELECT 1 FROM improvement_edits e WHERE e.id=s.id)")
	if e != nil {
		return e
	}
	var mismatches int
	e = tx.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT "+editColumns+" FROM "+rescue+" EXCEPT SELECT "+editColumns+" FROM improvement_edits)").Scan(&mismatches)
	if e != nil {
		return e
	}
	if mismatches != 0 {
		return fmt.Errorf("%d preserved rows conflict with existing data", mismatches)
	}
	if _, e = tx.ExecContext(ctx, "DROP TABLE "+rescue); e != nil {
		return e
	}
	return tx.Commit()
}
