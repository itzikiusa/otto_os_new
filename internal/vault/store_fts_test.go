//go:build sqlite_fts5

package vault

import (
	"context"
	"strings"
	"testing"
)

func TestSourceFTSRowidMapReplacesWithoutDuplicatesAndRepairsLegacy(t *testing.T) {
	repo, s := storeFixture(t)
	ctx := context.Background()
	id, e := repo.CreateVault(ctx, "ws", "FTS", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	if !repo.EnsureFTS(ctx) {
		t.Fatal("actual linked FTS5 unavailable")
	}
	n := prepared("a.md", "Alpha", "first phrase", nil, nil)
	if e = repo.indexNote(ctx, id, n, nil, FtsEnabled); e != nil {
		t.Fatal(e)
	}
	var before int64
	if e = s.Reader.QueryRowContext(ctx, "SELECT rid FROM vault_fts_ids WHERE vault_id=? AND path=?", id, n.Row.Path).Scan(&before); e != nil {
		t.Fatal(e)
	}
	n.Body = "second phrase"
	if e = repo.indexNote(ctx, id, n, nil, FtsEnabled); e != nil {
		t.Fatal(e)
	}
	var rid, count int64
	if e = s.Reader.QueryRowContext(ctx, "SELECT rid FROM vault_fts_ids WHERE vault_id=? AND path=?", id, n.Row.Path).Scan(&rid); e != nil || rid != before {
		t.Fatal(rid, before, e)
	}
	if e = s.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM vault_fts WHERE vault_id=?", id).Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
	if e = repo.RemoveNotesBatch(ctx, id, []string{n.Row.Path}); e != nil {
		t.Fatal(e)
	}
	if e = s.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM vault_fts_ids WHERE vault_id=?", id).Scan(&count); e != nil || count != 0 {
		t.Fatal(count, e)
	}
	// Source map initialization keeps newest legacy row, prunes duplicates and
	// marks missing body obligations even if unchanged source file signatures.
	if _, e = s.Writer.ExecContext(ctx, "DROP TABLE vault_fts_ids"); e != nil {
		t.Fatal(e)
	}
	for _, body := range []string{"old", "latest"} {
		if _, e = s.Writer.ExecContext(ctx, "INSERT INTO vault_fts(vault_id,path,title,body) VALUES(?,?,?,?)", id, "legacy.md", "Legacy", body); e != nil {
			t.Fatal(e)
		}
	}
	if !repo.EnsureFTS(ctx) {
		t.Fatal("legacy repair failed")
	}
	if e = s.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM vault_fts WHERE path='legacy.md'").Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
	var body string
	if e = s.Reader.QueryRowContext(ctx, "SELECT body FROM vault_fts WHERE path='legacy.md'").Scan(&body); e != nil || body != "latest" {
		t.Fatal(body, e)
	}
}

func TestSourceDirectFTSReplaceRemoveAndIndexedPlan(t *testing.T) {
	repo, s := storeFixture(t)
	ctx := context.Background()
	if !repo.EnsureFTS(ctx) {
		t.Fatal("linked FTS unavailable")
	}
	repo.FTSIndex(ctx, 1, "a.md", "A", "alpha first")
	repo.FTSIndex(ctx, 1, "b.md", "B", "beta")
	repo.FTSIndex(ctx, 1, "a.md", "A", "alpha second")
	repo.FTSIndex(ctx, 2, "a.md", "A", "other vault")
	var count int
	if e := s.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM vault_fts WHERE vault_id=1 AND vault_fts MATCH '"first"'`).Scan(&count); e != nil || count != 0 {
		t.Fatal("old body retained", count, e)
	}
	repo.FTSRemove(ctx, 1, "a.md")
	for _, id := range []int{1, 2} {
		if e := s.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM vault_fts WHERE vault_id=?", id).Scan(&count); e != nil || count != 1 {
			t.Fatal(id, count, e)
		}
	}
	rows, e := s.Reader.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT rid FROM vault_fts_ids WHERE vault_id=1 AND path='a.md'")
	if e != nil {
		t.Fatal(e)
	}
	indexed := false
	for rows.Next() {
		var a, b, c int
		var detail string
		if e = rows.Scan(&a, &b, &c, &detail); e != nil {
			t.Fatal(e)
		}
		indexed = indexed || strings.Contains(detail, "INDEX")
	}
	rows.Close()
	if !indexed {
		t.Fatal("FTS map lookup unindexed")
	}
	if !repo.EnsureFTS(ctx) {
		t.Fatal("repeat ensure")
	}
	if e = repo.DeleteVault(ctx, 2); e != nil {
		t.Fatal(e)
	}
	if e = s.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM vault_fts WHERE vault_id=2").Scan(&count); e != nil || count != 0 {
		t.Fatal(count, e)
	}
}
