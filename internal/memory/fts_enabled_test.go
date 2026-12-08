//go:build sqlite_fts5

package memory

import (
	"context"
	"strings"
	"testing"
)

func TestSourceMemoryActualFTSSearchStemmingSafeSyntaxAndLikeFallback(t *testing.T) {
	s, db := memoryFixture(t)
	ctx := context.Background()
	in := DefaultNewMemory()
	in.Scope = Workspace
	in.Kind = "fact"
	in.Body = "connecting services"
	rows, err := s.Save(ctx, "ws", "u", []NewMemory{in})
	if err != nil {
		t.Fatal(err)
	}
	if !s.WarmFTS(ctx) {
		t.Fatal("actual FTS5 unavailable in tagged gate")
	}
	text := "connection: (* OR)"
	hits, err := s.Search(ctx, "ws", MemoryQuery{Text: &text})
	if err != nil || len(hits) != 1 || hits[0].Memory.ID != rows[0].ID || strings.Contains(in.Body, "connection") {
		t.Fatal("porter FTS path not exercised", hits, err)
	}
	// Delete only the derived index row: an empty FTS result must use LIKE.
	if _, err := db.Writer.Exec(`DELETE FROM memories_fts`); err != nil {
		t.Fatal(err)
	}
	text = "connecting"
	hits, err = s.Search(ctx, "ws", MemoryQuery{Text: &text})
	if err != nil || len(hits) != 1 {
		t.Fatal("LIKE fallback lost memory", hits, err)
	}
}

func TestSourceMemoryActualFTSAtomicSaveFailureRepairAndNoop(t *testing.T) {
	s, store := memoryFixture(t)
	ctx := context.Background()
	if !s.WarmFTS(ctx) {
		t.Fatal("tagged SQLite must expose actual FTS5")
	}
	input := NewMemory{Collection: "findings", RecordType: "note", Scope: Workspace, Kind: "finding", Title: "SQL injection", Body: "Use parameters for secure queries", SourceKind: "analysis", Visibility: "shared"}
	saved, err := s.Save(ctx, "ws", "alice", []NewMemory{input})
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err = store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM memories_fts JOIN memories_fts_ids ON memories_fts.rowid=rid WHERE memories_fts.mid=? AND memories_fts MATCH 'parameters'`, saved[0].ID).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	// The source exact-live-duplicate returns unchanged without an FTS write.
	if _, err = store.Writer.ExecContext(ctx, `DELETE FROM memories_fts`); err != nil {
		t.Fatal(err)
	}
	dup, err := s.SaveDetailed(ctx, "ws", "alice", []NewMemory{input})
	if err != nil || dup[0].Outcome != Existing {
		t.Fatal(dup, err)
	}
	if err = store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM memories_fts`).Scan(&count); err != nil || count != 0 {
		t.Fatal("dedup unexpectedly rebuilt FTS", count, err)
	}
	repaired, err := s.ReconcileFTS(ctx)
	if err != nil || repaired < 1 {
		t.Fatal(repaired, err)
	}
	if err = store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM memories_fts`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	// Index failure rolls back its savepoint, preserving the actual memory row.
	if _, err = store.Writer.ExecContext(ctx, `DROP TABLE memories_fts`); err != nil {
		t.Fatal(err)
	}
	input.Body = "another distinct saved observation"
	saved, err = s.Save(ctx, "ws", "alice", []NewMemory{input})
	if err != nil || len(saved) != 1 {
		t.Fatal(saved, err)
	}
	next, err := New(store)
	if err != nil || !next.WarmFTS(ctx) {
		t.Fatal("fresh probe must repair index", err)
	}
	if err = store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM memories_fts`).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}
