package plan

import (
	"strings"
	"testing"
)

func TestMySQLClassicAndNewPlanWarnings(t *testing.T) {
	for _, v := range []any{map[string]any{"query_block": map[string]any{"using_filesort": true, "table": map[string]any{"table_name": "orders", "access_type": "ALL", "rows_examined_per_scan": float64(1000), "attached_condition": "filter"}}}, map[string]any{"query_plan": map[string]any{"inputs": []any{map[string]any{"table_name": "orders", "access_type": "table", "estimated_rows": float64(4), "condition": "filter"}}}}} {
		r := FromMySQLJSON(v)
		if r.Op != "query_block" || len(r.Children) != 1 || *r.Children[0].Object != "orders" || len(r.Children[0].Warnings) != 1 || *r.Children[0].Detail != "filter" {
			t.Fatal(r)
		}
	}
}
func TestPostgresChildrenAndUnicodeDetailCap(t *testing.T) {
	r := FromPGJSON([]any{map[string]any{"Plan": map[string]any{"Node Type": "Aggregate", "Plans": []any{map[string]any{"Node Type": "Seq Scan", "Relation Name": "orders", "Plan Rows": float64(5000), "Filter": strings.Repeat("界", 200)}}}}})
	if r.Op != "Aggregate" || len(r.Children) != 1 || len(r.Children[0].Warnings) != 1 || len([]rune(*r.Children[0].Detail)) != 160 {
		t.Fatal(r)
	}
}
func TestClickHouseNoFalseScanWarningAndText(t *testing.T) {
	r := FromClickHouseJSON(map[string]any{"Plan": map[string]any{"Node Type": "ReadFromMergeTree", "Description": "orders"}})
	if r.Op != "ReadFromMergeTree" || len(r.Warnings) != 0 || *r.Object != "orders" {
		t.Fatal(r)
	}
	r = FromClickHouseText([]string{" ", " ReadFromMergeTree ", "Filter"})
	if len(r.Children) != 2 || r.Children[0].Op != "ReadFromMergeTree" {
		t.Fatal(r)
	}
}
func TestMongoSlotBasedStageTrees(t *testing.T) {
	r := FromMongoQueryPlanner(map[string]any{"queryPlanner": map[string]any{"winningPlan": map[string]any{"queryPlan": map[string]any{"stage": "FETCH", "inputStage": map[string]any{"stage": "COLLSCAN", "filter": map[string]any{"x": 1}}}}}})
	if r.Op != "FETCH" || len(r.Children) != 1 || r.Children[0].Op != "COLLSCAN" || len(r.Children[0].Warnings) != 1 || *r.Children[0].Detail != "{\"x\":1}" {
		t.Fatal(r)
	}
}
