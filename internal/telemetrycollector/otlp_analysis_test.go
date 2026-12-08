package telemetrycollector

import (
	"encoding/json"
	"otto/internal/telemetry"
	"reflect"
	"strings"
	"testing"
)

func traceSpans(v map[string]any) []any {
	return v["resourceSpans"].([]any)[0].(map[string]any)["scopeSpans"].([]any)[0].(map[string]any)["spans"].([]any)
}
func TestSourceOTLPIsStandardJSONAndDoesNotExportErrorBodies(t *testing.T) {
	s := telemetry.NewSpanRecord("http.server", "server", 12.5)
	s.Status = "error"
	v := traceSpans(otlpTraces([]telemetry.SpanRecord{s}))[0].(map[string]any)
	if v["startTimeUnixNano"] != uintText(s.StartUnixNano) {
		t.Fatal(v)
	}
	if v["status"].(map[string]any)["code"] != 2 {
		t.Fatal(v)
	}
	logs := otlpErrors([]telemetry.SpanRecord{s})["resourceLogs"].([]any)[0].(map[string]any)["scopeLogs"].([]any)[0].(map[string]any)["logRecords"].([]any)
	if logs[0].(map[string]any)["body"].(map[string]any)["stringValue"] != "operation.error" {
		t.Fatal(logs)
	}
}
func TestSourceCancelledAndUnsetSpansStayDistinguishable(t *testing.T) {
	s := telemetry.NewSpanRecord("GET /api/v1/x", "server", 900)
	s.Status = "cancelled"
	v := traceSpans(otlpTraces([]telemetry.SpanRecord{s}))[0].(map[string]any)
	if v["name"] != "GET /api/v1/x [cancelled]" {
		t.Fatal(v)
	}
	if v["status"].(map[string]any)["code"] != 0 {
		t.Fatal(v)
	}
	if v["status"].(map[string]any)["message"] != "cancelled" {
		t.Fatal(v)
	}
	found := false
	for _, a := range v["attributes"].([]any) {
		m := a.(map[string]any)
		if m["key"] == "otto.status" && m["value"].(map[string]any)["stringValue"] == "cancelled" {
			found = true
		}
	}
	if !found {
		t.Fatal(v)
	}
	cancelled := "cancelled"
	if spanStatus("Unset", &cancelled) != "cancelled" {
		t.Fatal("lost status")
	}
	if spanStatus("Unset", nil) != "unset" {
		t.Fatal("unset became ok")
	}
	if spanStatus("Error", nil) != "error" {
		t.Fatal("lost error")
	}
	if spanStatus("Ok", nil) != "ok" {
		t.Fatal("lost ok")
	}
}
func TestSourceRankingExcludesFastHighVolumeOperations(t *testing.T) {
	fast := telemetry.OperationSummary{Count: 1000000, P95MS: .05, MaxMS: .09, TotalMS: 50000}
	slow := telemetry.OperationSummary{Component: "database", Name: "http.server", Count: 10, P95MS: 120, MaxMS: 300, TotalMS: 1800}
	found := rank([]telemetry.OperationSummary{fast, slow}, nil, telemetry.DefaultConfig(), 1)
	if len(found) != 1 {
		t.Fatal(found)
	}
	if found[0].Component != "database" {
		t.Fatal(found)
	}
}
func TestSourceRankingUsesSelfTimeAndCollapsesSharedTraces(t *testing.T) {
	op := func(n string, total float64, tr string) telemetry.OperationSummary {
		return telemetry.OperationSummary{Component: "git", Name: n, Count: 10, P95MS: 500, MaxMS: 900, TotalMS: total, TraceID: tr}
	}
	ops := []telemetry.OperationSummary{op("http.post.repos.fetch", 9000, "a"), op("git.fetch", 8800, "a"), op("git.status", 3000, "b")}
	self := map[operationKey]float64{{"git", "http.post.repos.fetch"}: 200, {"git", "git.fetch"}: 8800, {"git", "git.status"}: 3000}
	found := rank(ops, self, telemetry.DefaultConfig(), 1)
	names := []string{}
	for _, v := range found {
		names = append(names, v.Name)
	}
	if !reflect.DeepEqual(names, []string{"git.fetch", "git.status"}) {
		t.Fatal(found)
	}
	if found[0].SelfMS == nil || *found[0].SelfMS != 8800 {
		t.Fatal(found)
	}
	fallback := rank([]telemetry.OperationSummary{op("parent", 9000, "a"), op("child", 8800, "a")}, nil, telemetry.DefaultConfig(), 1)
	if len(fallback) != 1 {
		t.Fatal(fallback)
	}
	if fallback[0].Name != "parent" {
		t.Fatal(fallback)
	}
}
func TestOTLPMetricsPreserveAbsenceAndAttributeOrdering(t *testing.T) {
	cpu := .5
	v := otlpMetrics([]telemetry.ResourcePoint{{Timestamp: 120, Process: "daemon", CPUPercent: &cpu}})
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "otto.process.cpu") || strings.Contains(string(raw), "otto.process.rss") {
		t.Fatal(string(raw))
	}
	s := telemetry.NewSpanRecord("op", "server", 0)
	s.Attributes = map[string]any{"z": "last", "a": json.Number("42")}
	attrs := otlpAttributes(s)
	if attrs[1].(map[string]any)["key"] != "a" {
		t.Fatal(attrs)
	}
}
func TestOTLPProfileAndSpikeBodiesContainOnlyBoundedMetadata(t *testing.T) {
	profile := telemetry.NativeProfile{Format: "sample", DurationSeconds: 3, Frames: []string{"private frame body must not be exported"}}
	raw, err := json.Marshal(otlpProfile(profile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private frame body") || !strings.Contains(string(raw), "profile.captured") || !strings.Contains(string(raw), `"intValue":"1"`) {
		t.Fatal(string(raw))
	}
	raw, err = json.Marshal(otlpSpike(telemetry.ResourcePoint{Process: "daemon"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "resource.spike") || !strings.Contains(string(raw), `"doubleValue":0`) {
		t.Fatal(string(raw))
	}
}
