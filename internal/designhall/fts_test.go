//go:build sqlite_fts5

package designhall

import (
	"context"
	"strings"
	"testing"
)

func ftsRows(t *testing.T, s *Store) [][2]string {
	t.Helper()
	rows, e := s.pool.Reader.QueryContext(context.Background(), `SELECT artifact_id,body FROM design_search_fts ORDER BY artifact_id,rowid`)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	out := [][2]string{}
	for rows.Next() {
		var row [2]string
		if e = rows.Scan(&row[0], &row[1]); e != nil {
			t.Fatal(e)
		}
		out = append(out, row)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	return out
}
func TestSourceFTSWritesGoThroughRowIDMap(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	eq(t, s.EnsureFTS(ctx), true)
	s.FTSIndex(ctx, "A", "T", "", "first", "", "")
	s.FTSIndex(ctx, "B", "T", "", "other", "", "")
	s.FTSIndex(ctx, "A", "T", "", "second", "", "")
	eq(t, ftsRows(t, s), [][2]string{{"A", "second"}, {"B", "other"}})
	eq(t, s.FTSBody(ctx, "A"), str("second"))
	eq(t, s.FTSBody(ctx, "nope"), (*string)(nil))
	s.FTSRemove(ctx, "A")
	eq(t, ftsRows(t, s), [][2]string{{"B", "other"}})
	eq(t, s.FTSBody(ctx, "A"), (*string)(nil))
	mapped, e := s.stringRows(ctx, "fixture", `SELECT artifact_id FROM design_search_fts_ids ORDER BY artifact_id`)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, mapped, []string{"B"})
	rows, e := s.pool.Reader.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT rid FROM design_search_fts_ids WHERE artifact_id='B'`)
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
		indexed = indexed || strings.Contains(detail, "INDEX") || strings.Contains(detail, "PRIMARY KEY")
	}
	rows.Close()
	eq(t, indexed, true)
	insert(t, s, sourceArtifact("B", "w1"))
	hits, e := s.Search(ctx, "other", ArtifactFilter{})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(hits), 1)
}
func TestSourceLegacyFTSMapBuildsAndDeduplicates(t *testing.T) {
	pool, s := privateStore(t)
	ctx := context.Background()
	execFixture(t, pool, ftsCreateSQL)
	for _, row := range [][2]string{{"A", "old"}, {"B", "b"}, {"A", "new"}} {
		execFixture(t, pool, `INSERT INTO design_search_fts(artifact_id,title,tags,body,story,project)VALUES(?,'','',?,'','')`, row[0], row[1])
	}
	eq(t, s.EnsureFTS(ctx), true)
	eq(t, ftsRows(t, s), [][2]string{{"A", "new"}, {"B", "b"}})
	eq(t, s.EnsureFTS(ctx), true)
	s.FTSIndex(ctx, "A", "", "", "newest", "", "")
	eq(t, s.FTSBody(ctx, "A"), str("newest"))
	eq(t, len(ftsRows(t, s)), 2)
}
func TestSourceFTSScanFallbackKeepsMapConsistent(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	eq(t, s.EnsureFTS(ctx), true)
	s.FTSIndex(ctx, "A", "", "", "first", "", "")
	if e := s.ftsPutScan(ctx, "A", "", "", "fallback", "", ""); e != nil {
		t.Fatal(e)
	}
	s.FTSIndex(ctx, "A", "", "", "again", "", "")
	eq(t, ftsRows(t, s), [][2]string{{"A", "again"}})
	var mapped int
	e := s.pool.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM design_search_fts_ids m JOIN design_search_fts f ON f.rowid=m.rid WHERE m.artifact_id='A'`).Scan(&mapped)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, mapped, 1)
	if e = s.ftsDelScan(ctx, "A"); e != nil {
		t.Fatal(e)
	}
	eq(t, len(ftsRows(t, s)), 0)
	e = s.pool.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM design_search_fts_ids`).Scan(&mapped)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, mapped, 0)
}
func TestSourceStaleFTSMapNeverTouchesOtherArtifact(t *testing.T) {
	pool, s := privateStore(t)
	ctx := context.Background()
	eq(t, s.EnsureFTS(ctx), true)
	s.FTSIndex(ctx, "B", "", "", "bee", "", "")
	var rid int64
	if e := pool.Reader.QueryRowContext(ctx, `SELECT rid FROM design_search_fts_ids WHERE artifact_id='B'`).Scan(&rid); e != nil {
		t.Fatal(e)
	}
	execFixture(t, pool, `INSERT INTO design_search_fts_ids(artifact_id,rid)VALUES('X',?)`, rid)
	eq(t, s.FTSBody(ctx, "X"), (*string)(nil))
	s.FTSIndex(ctx, "X", "", "", "ex", "", "")
	s.FTSRemove(ctx, "X")
	eq(t, ftsRows(t, s), [][2]string{{"B", "bee"}})
	eq(t, s.FTSBody(ctx, "B"), str("bee"))
}
func TestSourceWorkspaceFiltersAndFTSSearch(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	eq(t, s.EnsureFTS(ctx), true)
	insert(t, s, sourceArtifact("A", "w1"))
	insert(t, s, sourceArtifact("B", "w2"))
	s.FTSIndex(ctx, "A", "Rewards landing", "hero", "Win more with rewards", "LOY-142 Rewards", "Launch")
	s.FTSIndex(ctx, "B", "Other", "", "nothing here", "", "")
	ws := []string{"w1", "w2"}
	f := ArtifactFilter{Workspaces: &ws}
	hits, e := s.Search(ctx, "reward", f)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(hits), 1)
	eq(t, hits[0].Artifact.ID, "A")
	only := []string{"w2"}
	hits, e = s.Search(ctx, "reward", ArtifactFilter{Workspaces: &only})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(hits), 0)
	none := []string{}
	listed, e := s.ListArtifacts(ctx, ArtifactFilter{Workspaces: &none})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(listed), 0)
	hits, e = s.Search(ctx, "", f)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(hits), 2)
	known, e := s.KnownWorkspaces(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(known), 2)
}
