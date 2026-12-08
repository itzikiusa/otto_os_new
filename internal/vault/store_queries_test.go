package vault

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
)

type countedReader struct {
	queryer
	count atomic.Int64
}

func (c *countedReader) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	c.count.Add(1)
	return c.queryer.QueryContext(ctx, q, args...)
}
func (c *countedReader) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	c.count.Add(1)
	return c.queryer.QueryRowContext(ctx, q, args...)
}
func TestSourceNeighborhoodQueriesAreChunkedAndDuplicatesConsumedOnce(t *testing.T) {
	repo, _ := storeFixture(t)
	ctx := context.Background()
	id, e := repo.CreateVault(ctx, "w", "neighbors", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	dest := "b.md"
	a := prepared("a.md", "A", "body", []string{"tag"}, []OutgoingLink{{RawTarget: "b", DstPath: &dest, Kind: "wiki"}, {RawTarget: "ghost", Kind: "wiki"}})
	b := prepared(dest, "B", "body", nil, nil)
	if e = repo.indexNotes(ctx, id, []PreparedNote{a, b}, FtsUnavailable); e != nil {
		t.Fatal(e)
	}
	paths := []string{"a.md", "a.md", "b.md"}
	for i := 0; i < 500; i++ {
		paths = append(paths, fmt.Sprintf("absent%03d", i))
	}
	counter := &countedReader{queryer: repo.reader}
	repo.reader = counter
	found, e := repo.NotesMetaFor(ctx, id, paths)
	if e != nil || len(found) != len(paths) || found[0].Meta == nil || found[1].Meta != nil || found[2].Meta == nil || counter.count.Load() != 2 {
		t.Fatal(found, e, counter.count.Load())
	}
	counter.count.Store(0)
	neighbors, e := repo.LinkNeighbors(ctx, id, []string{"a.md", "b.md"})
	if e != nil || len(neighbors) != 2 || counter.count.Load() != 1 {
		t.Fatal(neighbors, e, counter.count.Load())
	}
	tags, e := repo.NoteTagsFor(ctx, id, []string{"a.md", "b.md"})
	if e != nil || len(tags["a.md"]) != 1 || len(tags["b.md"]) != 0 {
		t.Fatal(tags, e)
	}
	edges, e := repo.AllEdges(ctx, id)
	if e != nil || len(edges) != 1 || edges[0].Destination != dest {
		t.Fatal(edges, e)
	}
	ghosts, e := repo.AllGhostEdges(ctx, id)
	if e != nil || len(ghosts) != 1 || ghosts[0].Destination != "ghost" {
		t.Fatal(ghosts, e)
	}
	notes, e := repo.AllNotes(ctx, id)
	if e != nil || len(notes) != 2 || notes[0].Path != "a.md" {
		t.Fatal(notes, e)
	}
	matches, e := repo.LinksMentioning(ctx, id, "b")
	if e != nil || len(matches) != 1 {
		t.Fatal(matches, e)
	}
}
func TestSourceFilteredSearchAndDirectDirectoryQueries(t *testing.T) {
	repo, _ := storeFixture(t)
	ctx := context.Background()
	id, e := repo.CreateVault(ctx, "w", "search", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	notes := []PreparedNote{}
	for i := 0; i < 100; i++ {
		notes = append(notes, prepared(fmt.Sprintf("noise/%03d.md", i), "Token match", "body", nil, nil))
	}
	ty := "Service"
	wanted := prepared("100%_literal/a.md", "100% exact", "body", []string{"parent/child"}, nil)
	wanted.Row.OKFType = &ty
	notes = append(notes, wanted, prepared("100%_literal/deep/b.md", "Nested", "body", nil, nil))
	if e = repo.indexNotes(ctx, id, notes, FtsUnavailable); e != nil {
		t.Fatal(e)
	}
	tag, prefix, kind := "parent", "100%_literal/", "sErViCe"
	counter := &countedReader{queryer: repo.reader}
	repo.reader = counter
	hits, e := repo.searchFiltered(ctx, id, searchMode{kind: searchFilterOnly}, SearchFilters{Tag: &tag, PathPrefix: &prefix, OKFType: &kind}, 1)
	if e != nil || len(hits) != 1 || hits[0].Path != wanted.Row.Path || counter.count.Load() != 1 {
		t.Fatal(hits, e, counter.count.Load())
	}
	hits, e = repo.searchFiltered(ctx, id, searchMode{kind: searchLike, text: "100%"}, SearchFilters{}, 10)
	if e != nil || len(hits) != 2 || hits[0].Score != float32(.1) || hits[1].Score != float32(.1) {
		t.Fatal(hits, e)
	}
	direct, e := repo.DirNotes(ctx, id, "100%_literal")
	if e != nil || len(direct) != 1 || direct[0].Path != wanted.Row.Path {
		t.Fatal(direct, e)
	}
	rows, e := repo.OKFRows(ctx, id)
	if e != nil || len(rows) != 102 {
		t.Fatal(len(rows), e)
	}
	// Assert actual indexed plans, not a counter attached to a fake store.
	for _, q := range []string{"SELECT path,title FROM vault_notes WHERE vault_id=1 AND path IN ('a.md')", "SELECT src_path,dst_path FROM vault_links WHERE vault_id=1 AND src_path IN ('a.md')", "SELECT path,tag FROM vault_tags WHERE vault_id=1 AND path IN ('a.md')"} {
		rows, e := repo.pool.Reader.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q)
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
			t.Fatal("unindexed", q)
		}
	}
}
