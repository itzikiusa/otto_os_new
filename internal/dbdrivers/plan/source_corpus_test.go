package plan

import (
	"encoding/json"
	"slices"
	"testing"
)

func sourceJSON(t *testing.T, s string) any {
	t.Helper()
	var v any
	if e := json.Unmarshal([]byte(s), &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceMySQLPlanAssertions(t *testing.T) {
	root := FromMySQLJSON(sourceJSON(t, `{"query_block":{"select_id":1,"ordering_operation":{"using_filesort":true,"table":{"table_name":"orders","access_type":"ALL","rows_examined_per_scan":1000,"rows_produced_per_join":1000,"attached_condition":"(orders.total > 10)"}}}}`))
	if root.Op != "query_block" || !slices.Contains(root.Warnings, "Using filesort") || len(root.Children) != 1 {
		t.Fatal(root)
	}
	n := root.Children[0]
	if n.Op != "ALL" || n.Object == nil || *n.Object != "orders" || n.EstRows == nil || *n.EstRows != 1000 || !slices.Contains(n.Warnings, "full table scan") || n.Detail == nil || *n.Detail != "(orders.total > 10)" {
		t.Fatal(n)
	}
	root = FromMySQLJSON(sourceJSON(t, `{"query_plan":{"operation":"Filter: (orders.total_cents > 0)","access_type":"filter","inputs":[{"operation":"Table scan on orders","table_name":"orders","access_type":"table","estimated_rows":4.0,"condition":"(orders.total_cents > 0)"}]}}`))
	if len(root.Children) != 1 {
		t.Fatal(root)
	}
	n = root.Children[0]
	if n.Object == nil || *n.Object != "orders" || n.EstRows == nil || *n.EstRows != 4 || !slices.Contains(n.Warnings, "full table scan") || n.Detail == nil || *n.Detail != "(orders.total_cents > 0)" {
		t.Fatal(n)
	}
	root = FromMySQLJSON(sourceJSON(t, `{"query_block":{"table":{"table_name":"customers","access_type":"eq_ref","key":"PRIMARY","rows_examined_per_scan":1}}}`))
	n = root.Children[0]
	if n.Op != "eq_ref" || len(n.Warnings) != 0 || n.Detail == nil || *n.Detail != "key: PRIMARY" {
		t.Fatal(n)
	}
}
func TestSourcePostgresPlanAssertions(t *testing.T) {
	root := FromPGJSON(sourceJSON(t, `[{"Plan":{"Node Type":"Aggregate","Plan Rows":1,"Plans":[{"Node Type":"Seq Scan","Relation Name":"orders","Plan Rows":5000,"Filter":"(status = 'paid')"}]}}]`))
	if root.Op != "Aggregate" || len(root.Children) != 1 {
		t.Fatal(root)
	}
	n := root.Children[0]
	if n.Op != "Seq Scan" || n.Object == nil || *n.Object != "orders" || n.EstRows == nil || *n.EstRows != 5000 || !slices.Contains(n.Warnings, "sequential scan (full table)") {
		t.Fatal(n)
	}
	root = FromPGJSON(sourceJSON(t, `[{"Plan":{"Node Type":"Index Scan","Relation Name":"customers","Index Name":"customers_pkey","Plan Rows":1,"Index Cond":"(id = 1)"}}]`))
	if root.Op != "Index Scan" || root.Object == nil || *root.Object != "customers" || len(root.Warnings) != 0 || root.Detail == nil || *root.Detail != "(id = 1)" {
		t.Fatal(root)
	}
}
func TestSourceClickHousePlanAssertions(t *testing.T) {
	root := FromClickHouseJSON(sourceJSON(t, `[{"Plan":{"Node Type":"Expression","Plans":[{"Node Type":"ReadFromMergeTree","Description":"analytics.events"}]}}]`))
	if root.Op != "Expression" || len(root.Children) != 1 || root.Children[0].Op != "ReadFromMergeTree" || len(root.Children[0].Warnings) != 0 {
		t.Fatal(root)
	}
	root = FromClickHouseText([]string{"Expression (Projection)", "  ReadFromMergeTree (analytics.events)", "  "})
	if root.Op != "EXPLAIN" || len(root.Children) != 2 || root.Children[0].Op != "Expression (Projection)" {
		t.Fatal(root)
	}
}
func TestSourceMongoPlanAssertions(t *testing.T) {
	for _, raw := range []string{`{"queryPlanner":{"winningPlan":{"stage":"COLLSCAN","filter":{"status":"paid"}}}}`, `{"queryPlanner":{"winningPlan":{"queryPlan":{"stage":"COLLSCAN"}}}}`} {
		root := FromMongoQueryPlanner(sourceJSON(t, raw))
		if root.Op != "COLLSCAN" || !slices.Contains(root.Warnings, "collection scan (COLLSCAN)") {
			t.Fatal(root)
		}
	}
	root := FromMongoQueryPlanner(sourceJSON(t, `{"queryPlanner":{"winningPlan":{"stage":"FETCH","inputStage":{"stage":"IXSCAN","indexName":"status_1","keyPattern":{"status":1}}}}}`))
	if root.Op != "FETCH" || len(root.Children) != 1 {
		t.Fatal(root)
	}
	ix := root.Children[0]
	if ix.Op != "IXSCAN" || ix.Object == nil || *ix.Object != "status_1" || len(root.Warnings) != 0 || len(ix.Warnings) != 0 {
		t.Fatal(root)
	}
}
