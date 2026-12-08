package mysql

import (
	"context"
	"net"
	"otto/internal/dbdrivers/model"
	"strings"
	"testing"
)

func TestMySQLSpecificCompletionFunctionsKeepSourceSignatures(t *testing.T) {
	items := assembleCompletion(&model.SchemaSnapshot{}, model.CompletionContext{Prefix: "SELECT COU"})
	found := false
	for _, i := range items {
		if i.Label == "COUNT" {
			found = true
			if i.Kind != model.CompletionFunction || i.Detail == nil || *i.Detail != "COUNT(expr) — number of rows" {
				t.Fatal(i)
			}
		}
	}
	if !found {
		t.Fatal("source MySQL function catalog absent", items)
	}
}
func TestNativeQueryPlanWrapsExplainInReadOnlyTransaction(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q == "SELECT CONNECTION_ID(), DATABASE()" {
			_ = mysqlTextRows(c, []string{"id", "database"}, [][]*string{{ptr("66"), nil}})
			return true
		}
		if q == "EXPLAIN FORMAT=JSON SELECT * FROM t" {
			_ = mysqlTextRows(c, []string{"EXPLAIN"}, textRows([]string{`{"query_block":{"table":{"table_name":"t","access_type":"ALL","rows_examined_per_scan":5}}}`}))
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
	plan, e := newCatalog(p).queryPlan(context.Background(), cfg, " SELECT * FROM t;; ", nil)
	if e != nil || plan.Engine != "mysql" || plan.Root.Op != "query_block" || len(plan.Root.Children) != 1 || plan.Root.Children[0].Object == nil || *plan.Root.Children[0].Object != "t" {
		t.Fatal(plan, e)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var begin, rollback bool
	for _, q := range f.queries {
		begin = begin || q == "START TRANSACTION READ ONLY"
		rollback = rollback || q == "ROLLBACK"
		if strings.TrimSpace(q) == "SELECT * FROM t" {
			t.Fatal("plan executed original statement")
		}
	}
	if !begin || !rollback {
		t.Fatal("source read-only transaction cleanup absent", f.queries)
	}
}
