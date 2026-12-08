package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestUsageReportWorker(t *testing.T) {
	const rows = `[
  {"day":"2026-11-30","provider":"p2","model":"B","events":1,"input_tokens":3,"total_tokens":8,"cost_usd":0.0000014},
  {"day":"2026-11-30","provider":"p1","model":"A","events":1,"output_tokens":3,"total_tokens":8,"cost_usd":0.0000014},
  {"day":"2026-12-01","provider":"z","model":"zero","events":7},
  {"day":"2026-12-02","provider":"p1","model":"free","events":1,"cache_read_tokens":2,"cache_write_tokens":1,"total_tokens":3}
]`
	result := process([]byte(`{"version":1,"input":{"operation":"report","grouped":` + rows + `,"daily_models":true}}`))
	if result.Error != "" {
		t.Fatalf("worker report failed: %q", result.Error)
	}
	wire, err := json.Marshal(result.Output)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Daily []struct {
			Day    string
			Events uint64
		}
		Monthly     []struct{ Month string }
		Models      []struct{ Model string }
		DailyModels []struct{ Model string } `json:"daily_models"`
		Totals      struct {
			Total uint64  `json:"total_tokens"`
			Cost  float64 `json:"cost_usd"`
		}
	}
	if err := json.Unmarshal(wire, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Daily) != 3 || got.Daily[1].Day != "2026-12-01" || got.Daily[1].Events != 7 || got.Monthly[0].Month != "2026-11" || got.Monthly[1].Month != "2026-12" || got.Totals.Total != 19 || got.Totals.Cost != 0.000003 {
		t.Fatalf("daily/monthly/totals changed: %s", wire)
	}
	var sortedModels, scannedModels []string
	for _, model := range got.Models {
		sortedModels = append(sortedModels, model.Model)
	}
	for _, model := range got.DailyModels {
		scannedModels = append(scannedModels, model.Model)
	}
	if !reflect.DeepEqual(sortedModels, []string{"A", "B", "free"}) || !reflect.DeepEqual(scannedModels, []string{"B", "A", "free"}) {
		t.Fatalf("incorrect order or zero filtering: %s", wire)
	}
}

func TestUsageReportWorkerDefaultsToEmptyArrays(t *testing.T) {
	result := process([]byte(`{"version":1,"input":{"operation":"report","grouped":[],"daily_models":false}}`))
	wire, err := json.Marshal(result.Output)
	if err != nil || result.Error != "" {
		t.Fatalf("unexpected output %s, %v, %q", wire, err, result.Error)
	}
	var tables map[string]json.RawMessage
	if err := json.Unmarshal(wire, &tables); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"daily", "monthly", "models", "daily_models"} {
		if string(tables[name]) != "[]" {
			t.Errorf("table %s must be an empty array: %s", name, wire)
		}
	}
}
