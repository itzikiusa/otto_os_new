package dbviewer

import (
	"encoding/json"
	"otto/internal/dbdrivers/model"
	"strings"
	"testing"
)

func TestMultiRunWireViewsAndPlanHash(t *testing.T) {
	shop := "shop"
	targets := []PlannedTarget{{ConnectionID: "c1", Node: &shop}, {ConnectionID: "c2"}}
	runs := []PlannedRun{{Target: 0, Statement: "SELECT 1"}, {Target: 1, Statement: "SELECT 2"}}
	if got := MultiRunPlanHash(targets, runs); got != "4befc24819e23e2d376426425bfc8131" {
		t.Fatal(got)
	}
	runs[0].Statement = "SELECT 3"
	if MultiRunPlanHash(targets, runs) == "4befc24819e23e2d376426425bfc8131" {
		t.Fatal("statement omitted from digest")
	}
	summary := SummarizeMultiRun([]string{"ok", "failed", "ok", "skipped", "running", "pending", "cancelled"})
	if summary.Total != 7 || summary.OK != 2 || summary.Failed != 1 || summary.Skipped != 1 || summary.Running != 1 || summary.Pending != 1 || summary.Cancelled != 1 {
		t.Fatal(summary)
	}
	b := mustValue(json.Marshal(MultiRunJobView{Engine: model.Redis, Targets: []PlannedTarget{}, Items: []MultiRunItemView{}, Summary: summary}))
	s := string(b)
	if strings.Contains(s, "partial") || strings.Contains(s, "finished_at") || !strings.Contains(s, `"targets":[]`) {
		t.Fatal(s)
	}
	b = mustValue(json.Marshal(MultiRunItemView{Status: "cancelled", Values: []ParamValue{}}))
	s = string(b)
	if strings.Contains(s, "rows_affected") || strings.Contains(s, "result_dropped") || !strings.Contains(s, `"has_result":false`) {
		t.Fatal(s)
	}
}
