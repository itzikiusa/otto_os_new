package runwithottorepo

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
)

const activePredicate = "status NOT IN ('completed','failed','rejected','cancelled')"

func (r *Repository) changed(ctx context.Context, label, query string, args ...any) (bool, error) {
	var changed bool
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return repoError(label, err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return repoError(label, err)
		}
		changed = count == 1
		return nil
	})
	return changed, err
}
func (r *Repository) SetStatusCAS(ctx context.Context, id string, from, to Status) (bool, error) {
	return r.changed(ctx, "set run status (cas)", "UPDATE otto_runs SET status=?,updated_at=? WHERE id=? AND status=?", to, chronotime.Now().RFC3339(), id, from)
}
func (r *Repository) SetStatus(ctx context.Context, id string, to Status) error {
	_, err := r.changed(ctx, "set run status", "UPDATE otto_runs SET status=?,updated_at=? WHERE id=?", to, chronotime.Now().RFC3339(), id)
	return err
}
func (r *Repository) CancelIfActive(ctx context.Context, id string) (bool, error) {
	return r.changed(ctx, "cancel run", "UPDATE otto_runs SET status='cancelled',updated_at=? WHERE id=? AND "+activePredicate, chronotime.Now().RFC3339(), id)
}
func (r *Repository) SetError(ctx context.Context, id, message string) (bool, error) {
	return r.changed(ctx, "set run error", "UPDATE otto_runs SET status='failed',error=?,updated_at=? WHERE id=? AND "+activePredicate, message, chronotime.Now().RFC3339(), id)
}
