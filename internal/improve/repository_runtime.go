package improve

import (
	"context"
	"database/sql"
	"otto/internal/core"
)

func (r repository) getEdit(ctx context.Context, id string) (editRow, error) {
	return scanEdit(r.store.Reader.QueryRowContext(ctx, "SELECT "+editColumns+" FROM improvement_edits WHERE id=?", id), "edit")
}
func (r repository) setEditStatus(ctx context.Context, id string, from, to EditStatus, actor *string) (*editRow, error) {
	var applied *string
	if to == EditApplied {
		at := timestamp()
		applied = &at
	}
	var changed int64
	x := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, x := tx.ExecContext(ctx, `UPDATE improvement_edits SET status=?,actor=COALESCE(?,actor),applied_at=COALESCE(?,applied_at) WHERE id=? AND status=?`, string(to), actor, applied, id, string(from))
		if x != nil {
			return x
		}
		changed, x = result.RowsAffected()
		return x
	})
	if x != nil {
		return nil, dbError("set edit status", x)
	}
	if changed == 0 {
		return nil, nil
	}
	row, x := r.getEdit(ctx, id)
	return &row, x
}
func (e *Engine) decide(ctx context.Context, id string, from, to EditStatus, actor string) (Edit, error) {
	row, x := e.repo.setEditStatus(ctx, id, from, to, &actor)
	if x != nil {
		return Edit{}, x
	}
	if row == nil {
		return Edit{}, core.Error{Kind: core.Invalid, Detail: "edit is no longer " + string(from)}
	}
	return publicEdit(*row), nil
}
