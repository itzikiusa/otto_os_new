package mongodb

import (
	"testing"
	"time"
)

// Pinned Rust write_result delegates to QueryResult::message before annotating
// affected rows and duration. The status row is a visible query result even for
// zero matched documents; the independent affected count remains zero.
func TestSourceMongoWriteStatusHasSingleResultCell(t *testing.T) {
	for _, tc := range []struct {
		n       uint64
		message string
	}{{0, "deleted 0"}, {1, "inserted 1"}, {2, "matched 2, modified 1"}, {1, "created index name_é"}} {
		r := writeResult(tc.n, tc.message, time.Now())
		if len(r.Columns) != 1 || r.Columns[0].Name != "result" || len(r.Rows) != 1 || len(r.Rows[0]) != 1 || r.Rows[0][0] != tc.message {
			t.Fatalf("status must remain a one-cell result: %#v", r)
		}
		if r.Message == nil || *r.Message != tc.message || r.RowsAffected == nil || *r.RowsAffected != tc.n {
			t.Fatalf("message/affected metadata lost: %#v", r)
		}
		if r.Stats.RowCount != 0 || r.Errored || r.Truncated || len(r.MoreResults) != 0 {
			t.Fatalf("write status metadata changed: %#v", r)
		}
	}
}
