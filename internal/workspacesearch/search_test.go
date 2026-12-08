package workspacesearch

import (
	"context"
	"fmt"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

func searchFixture(t *testing.T) *state.Store {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func TestSourceEveryProjectionValidAndEmpty(t *testing.T) {
	s := searchFixture(t)
	for _, p := range projections {
		rows, e := metadata(context.Background(), s, p, "empty", "needle", 5)
		if e != nil || len(rows) != 0 {
			t.Fatal(p.kind, rows, e)
		}
	}
}
func TestSourceBoundedUnicodeLateMatchesAndWorkspace(t *testing.T) {
	s := searchFixture(t)
	ctx := context.Background()
	_, e := s.Writer.ExecContext(ctx, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w','w','/private/fixture-w','2026-01-01T00:00:00Z'),('other','other','/private/fixture-other','2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	tx, e := s.Writer.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	for i := 0; i < 10000; i++ {
		name := fmt.Sprintf("ordinary %d", i)
		if i >= 9980 {
			name = fmt.Sprintf("ÉCOLE %d", i)
		}
		ws := "w"
		if i == 9999 {
			ws = "other"
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES(?,?,?,?,'2026-01-01T00:00:00Z')`, fmt.Sprint(i), ws, name, fmt.Sprintf("/private/fixture-%d", i))
		if e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	p := projections[5]
	rows, e := metadata(ctx, s, p, "w", "école", 5)
	if e != nil || len(rows) != 5 {
		t.Fatal(rows, e)
	}
	for _, r := range rows {
		if !strings.HasPrefix(r.hit.Title, "ÉCOLE") {
			t.Fatal(r)
		}
	}
	rows, e = metadata(ctx, s, p, "w", "9999", 5)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	rows, e = metadata(ctx, s, p, "other", "école", 5)
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	rows, e = metadata(ctx, s, p, "w", "", 0)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
func TestSourceHeavyRowProjectionsUseCoveringIndexes(t *testing.T) {
	s := searchFixture(t)
	for _, v := range []struct {
		p     projection
		index string
	}{{projections[7], "idx_canvas_scenes_search"}, {projections[2], "idx_api_requests_search"}} {
		rows, e := s.Reader.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+v.p.sql, "w")
		if e != nil {
			t.Fatal(e)
		}
		plan := ""
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if e = rows.Scan(&id, &parent, &unused, &detail); e != nil {
				t.Fatal(e)
			}
			plan += detail
		}
		if e = rows.Err(); e != nil {
			t.Fatal(e)
		}
		rows.Close()
		if !strings.Contains(plan, "COVERING INDEX "+v.index) {
			t.Fatal(v.p.kind, plan)
		}
	}
}
