package history

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"strings"
)

const MissingMarkTTLSeconds int64 = 3600

func marks(n int) string { return strings.TrimRight(strings.Repeat("?,", n), ",") }

// These source helpers are intentionally best effort. Read errors leave every
// row eligible for a new scan; a captured path clears the mark atomically.
func (r *IndexRepo) FreshMissingMarks(ctx context.Context, ids []string) map[string]bool {
	out := map[string]bool{}
	oldest := chronotime.Now().Unix() - MissingMarkTTLSeconds
	for start := 0; start < len(ids); start += 400 {
		chunk := ids[start:min(start+400, len(ids))]
		args := []any{oldest}
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, e := r.store.Reader.QueryContext(ctx, "SELECT id FROM sessions WHERE transcript_missing_at>=? AND transcript_path IS NULL AND id IN ("+marks(len(chunk))+")", args...)
		if e != nil {
			continue
		}
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				out[id] = true
			}
		}
		rows.Close()
	}
	return out
}
func (r *IndexRepo) MarkMissing(ctx context.Context, ids []string) {
	now := chronotime.Now().Unix()
	for start := 0; start < len(ids); start += 400 {
		chunk := ids[start:min(start+400, len(ids))]
		args := []any{now}
		for _, id := range chunk {
			args = append(args, id)
		}
		_ = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
			_, e := tx.ExecContext(ctx, "UPDATE sessions SET transcript_missing_at=? WHERE transcript_path IS NULL AND id IN ("+marks(len(chunk))+")", args...)
			return e
		})
	}
}
func (r *IndexRepo) RecordFound(ctx context.Context, id, path string) {
	_ = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "UPDATE sessions SET transcript_path=?,transcript_missing_at=NULL WHERE id=?", path, id)
		return e
	})
}
