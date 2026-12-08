package mysql

import (
	"context"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"net"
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
			_ = mysqlFixtureRows(c, []string{"EXPLAIN"}, textRows([]string{`{"query_block":{"table":{"table_name":"t","access_type":"ALL","rows_examined_per_scan":5}}}`}), true)
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
	plan, e := newCatalog(p).queryPlan(context.Background(), cfg, " SELECT * FROM t;; ", nil, false)
	if e != nil || plan.Engine != "mysql" || plan.Root.Op != "query_block" || len(plan.Root.Children) != 1 || plan.Root.Children[0].Object == nil || *plan.Root.Children[0].Object != "t" {
		t.Fatal(plan, e)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prepared) != 1 || f.prepared[0] != "EXPLAIN FORMAT=JSON SELECT * FROM t" {
		t.Fatal("EXPLAIN was not prepared as a single statement", f.prepared)
	}
	if f.closedPrepared != 1 {
		t.Fatal("EXPLAIN did not close its prepared statement", f.closedPrepared)
	}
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

func TestInstalledQueryPlanDefersMariaDBBeforePreparing(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q != "SELECT CONNECTION_ID(), DATABASE(), VERSION()" {
			return false
		}
		_ = mysqlTextRows(c, []string{"id", "database", "version"}, [][]*string{{ptr("66"), nil, ptr("11.8.9-MariaDB")}})
		return true
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
	plan, err := newCatalog(p).queryPlan(context.Background(), cfg, "SELECT * FROM t", nil, true)
	if err != nil || plan != nil {
		t.Fatalf("MariaDB plan should stay bundled: %+v, %v", plan, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prepared) != 0 {
		t.Fatal("MariaDB fallback prepared EXPLAIN", f.prepared)
	}
	for _, query := range f.queries {
		if query == "START TRANSACTION READ ONLY" || strings.HasPrefix(query, "EXPLAIN") {
			t.Fatal("MariaDB fallback executed a plan command", query)
		}
	}
}
