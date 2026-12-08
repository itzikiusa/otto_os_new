package workgraph

import (
	"context"
	"database/sql"
	"fmt"
	"otto/internal/core"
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
func TestSourceGraphAndReconcileQueryBudgetsAndIndexedPlans(t *testing.T) {
	r, s, _, _ := fixture(t)
	ctx := context.Background()
	ids := []string{}
	if e := s.WithWrite(ctx, func(tx *sql.Tx) error {
		for i := 0; i < 600; i++ {
			id := core.NewID()
			ids = append(ids, id)
			_, e := tx.Exec("INSERT INTO work_items(id,workspace_id,kind,source_id,title,status,owner_kind,risk_level,cost_so_far,created_at,updated_at) VALUES(?,'w1','session',?,?,'running','user','medium',0,'2026-01-01T00:00:00+00:00','2026-01-01T00:00:00+00:00')", id, fmt.Sprint(i), fmt.Sprint("item ", i))
			if e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	if _, e := r.AddEdge(ctx, "w1", ids[0], ids[1], RelationSpawned); e != nil {
		t.Fatal(e)
	}
	if _, e := r.RequestApproval(ctx, "w1", ids[3], nil, "u1"); e != nil {
		t.Fatal(e)
	}
	if _, e := r.RequestApproval(ctx, "w1", ids[3], nil, "u1"); e != nil {
		t.Fatal(e)
	}
	if _, e := r.RequestApproval(ctx, "w2", ids[4], nil, "u1"); e != nil {
		t.Fatal(e)
	}
	counter := &countedReader{queryer: r.reader}
	r.reader = counter
	g, e := r.Graph(ctx, "w1", MissionFilter{Limit: ptr(int64(1000))})
	if e != nil || len(g.Nodes) != 600 || len(g.Edges) != 1 || counter.count.Load() != 4 {
		t.Fatal(len(g.Nodes), len(g.Edges), counter.count.Load(), e)
	}
	flagged := []string{}
	for _, node := range g.Nodes {
		if node.NeedsApproval {
			flagged = append(flagged, node.ID)
		}
	}
	if len(flagged) != 1 || flagged[0] != ids[3] {
		t.Fatal("workspace approval leak", flagged)
	}
	if _, e = r.AddArtifact(ctx, NewArtifact{WorkspaceID: "w1", WorkItemID: ids[0], Kind: ArtifactSession, Title: "open", Reference: ptr("0")}); e != nil {
		t.Fatal(e)
	}
	keys := []SourceKey{}
	for i := 0; i < 600; i++ {
		keys = append(keys, SourceKey{KindSession, fmt.Sprint(i)})
	}
	keys = append(keys, SourceKey{KindSwarm, "1"})
	counter.count.Store(0)
	found, e := r.FindBySources(ctx, "w1", keys, ArtifactSession)
	if e != nil || len(found) != 600 || counter.count.Load() != 2 || !found[SourceKey{KindSession, "0"}].HasArtifact {
		t.Fatal(len(found), counter.count.Load(), e)
	}
	if _, bad := found[SourceKey{KindSwarm, "1"}]; bad {
		t.Fatal("cross-product key leaked")
	}
	counter.count.Store(0)
	empty, e := r.FindBySources(ctx, "w1", nil, ArtifactSession)
	if e != nil || len(empty) != 0 || counter.count.Load() != 0 {
		t.Fatal(empty, e)
	}
	for _, q := range []string{"SELECT 1 FROM work_artifacts WHERE work_item_id=? AND kind=? AND \"ref\" IS ? LIMIT 1", "SELECT work_item_id,COUNT(*) FROM work_approvals WHERE workspace_id=? AND status='pending' GROUP BY work_item_id"} {
		args := []any{"w1"}
		if strings.Contains(q, "work_artifacts") {
			args = []any{ids[0], "session", "0"}
		}
		rows, e := s.Reader.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q, args...)
		if e != nil {
			t.Fatal(e)
		}
		plan := ""
		for rows.Next() {
			var a, b, c int
			var detail string
			if e = rows.Scan(&a, &b, &c, &detail); e != nil {
				t.Fatal(e)
			}
			plan += detail
		}
		rows.Close()
		if !strings.Contains(plan, "USING") || strings.Contains(plan, "SCAN work_artifacts") {
			t.Fatal(plan)
		}
	}
}
func TestNoopUpsertDoesNotExecuteUpdate(t *testing.T) {
	r, s, _, _ := fixture(t)
	u := up("s")
	item := mustItem(t, r, u)
	execSQL(t, s, "CREATE TRIGGER forbid_work_update BEFORE UPDATE ON work_items BEGIN SELECT RAISE(ABORT,'unexpected update');END")
	if _, e := r.UpsertItem(context.Background(), u); e != nil {
		t.Fatal("unchanged row wrote", e)
	}
	u.Title = "changed"
	if _, e := r.UpsertItem(context.Background(), u); e == nil {
		t.Fatal("guard fixture not effective")
	}
	v, e := r.GetItem(context.Background(), "w1", item.ID)
	if e != nil || v.Title != "fix login" {
		t.Fatal(v, e)
	}
}
