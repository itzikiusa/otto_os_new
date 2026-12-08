package history

import (
	"context"
	"database/sql"
	"fmt"
	"otto/internal/chronotime"
	"testing"
)

func TestMissingMarksChunkExpireAndClearOnCapture(t *testing.T) {
	r := indexFixture(t)
	seedSessions(t, r, 405)
	ctx := context.Background()
	ids := []string{}
	for i := 0; i < 405; i++ {
		ids = append(ids, fmt.Sprintf("s%05d", i))
	}
	r.MarkMissing(ctx, ids)
	fresh := r.FreshMissingMarks(ctx, ids)
	if len(fresh) != 405 {
		t.Fatal(len(fresh))
	}
	r.RecordFound(ctx, ids[0], "/private/synthetic/transcript.jsonl")
	fresh = r.FreshMissingMarks(ctx, ids)
	if fresh[ids[0]] || len(fresh) != 404 {
		t.Fatal(len(fresh))
	}
	r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE sessions SET transcript_missing_at=? WHERE id=?", chronotime.Now().Unix()-3601, ids[1])
		return e
	})
	fresh = r.FreshMissingMarks(ctx, ids)
	if fresh[ids[1]] || len(fresh) != 403 {
		t.Fatal(len(fresh))
	}
	r.MarkMissing(ctx, []string{ids[0]})
	var missing sql.NullInt64
	if e := r.store.Reader.QueryRowContext(ctx, "SELECT transcript_missing_at FROM sessions WHERE id=?", ids[0]).Scan(&missing); e != nil || missing.Valid {
		t.Fatal(missing, e)
	}
}
