package sessionsrepo

import (
	"context"
	"database/sql"

	"otto/internal/chronotime"
	"otto/internal/sessionmodel"
)

// TryUpdateObservedStatus leaves a busy observation unconsumed for a later
// tick. All actual user/lifecycle mutations retain UpdateStatus/WithWrite.
func (r *Repo) TryUpdateObservedStatus(ctx context.Context, id string, status sessionmodel.Status, keepActivity bool) (bool, error) {
	admitted, e := r.store.TryWithWrite(ctx, func(tx *sql.Tx) error {
		if keepActivity {
			_, e := tx.ExecContext(ctx, "UPDATE sessions SET status=? WHERE id=?", status, id)
			return e
		}
		_, e := tx.ExecContext(ctx, "UPDATE sessions SET status=?,last_active_at=? WHERE id=?", status, storageTime(chronotime.Now()), id)
		return e
	})
	if e != nil {
		return admitted, dbError("update observed session status", e)
	}
	return admitted, nil
}
