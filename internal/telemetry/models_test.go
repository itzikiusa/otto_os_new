package telemetry

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func wireObject(t *testing.T, v any) map[string]json.RawMessage {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	var out map[string]json.RawMessage
	if e = json.Unmarshal(b, &out); e != nil {
		t.Fatal(e)
	}
	return out
}
func TestSourceLeafDTOsKeepResponseShapesAndNumericKinds(t *testing.T) {
	status := Status{}
	s := wireObject(t, status)
	for _, key := range []string{"enabled", "collector_ready", "collector_version", "queued", "buffered_samples", "dropped", "exported", "collector_send_failed", "collector_queue_size", "last_flush_at", "last_error", "last_analysis_at", "next_analysis_at", "native_profiling_supported"} {
		if _, ok := s[key]; !ok {
			t.Fatal("missing wirefield", key, s)
		}
	}
	for _, key := range []string{"last_flush_at", "last_error", "last_analysis_at", "next_analysis_at"} {
		if string(s[key]) != "null" {
			t.Fatal(key, string(s[key]))
		}
	}
	op := wireObject(t, OperationSummary{})
	for _, key := range []string{"p50_ms", "p95_ms", "max_ms", "total_ms"} {
		if string(op[key]) != "0.0" {
			t.Fatal(key, string(op[key]))
		}
	}
	for _, key := range []string{"count", "errors"} {
		if string(op[key]) != "0" {
			t.Fatal(key, string(op[key]))
		}
	}
	point := wireObject(t, ResourcePoint{Timestamp: -1, Process: "daemon"})
	if string(point["timestamp"]) != "-1" || string(point["cpu_percent"]) != "null" || string(point["rss_mb"]) != "null" || string(point["host_load"]) != "null" {
		t.Fatal(point)
	}
	overview := wireObject(t, Overview{Hours: 24})
	if string(overview["operations"]) != "[]" || string(overview["resources"]) != "[]" {
		t.Fatal(overview)
	}
	suggestion := wireObject(t, Suggestion{})
	for _, key := range []string{"self_ms", "peak_cpu_percent", "peak_rss_mb"} {
		if string(suggestion[key]) != "null" {
			t.Fatal(key, string(suggestion[key]))
		}
	}
	profile := wireObject(t, NativeProfile{})
	if string(profile["frames"]) != "[]" || string(profile["duration_seconds"]) != "0" {
		t.Fatal(profile)
	}
	f := math.Inf(1)
	point = wireObject(t, ResourcePoint{CPUPercent: &f})
	if string(point["cpu_percent"]) != "null" {
		t.Fatal(point)
	}
}
func TestSourceDTODeserializationDefaultsAreFieldSpecific(t *testing.T) {
	// Derive(Default) is not serde(default). The historical fields remain required.
	for _, v := range []any{&Status{}, &OperationSummary{}, &ResourcePoint{}, &Overview{}, &Suggestion{}, &NativeProfile{}} {
		if e := json.Unmarshal([]byte(`{}`), v); e == nil || !strings.Contains(e.Error(), "missing field") {
			t.Fatal(reflect.TypeOf(v), e)
		}
	}
	raw := `{"enabled":false,"collector_ready":false,"collector_version":"0.162.0","queued":0,"dropped":0,"exported":0,"native_profiling_supported":false,"future":"\ud800"}`
	var s Status
	if e := json.Unmarshal([]byte(raw), &s); e != nil {
		t.Fatal("ordinary response unknown fields changed", e)
	}
	if s.BufferedSamples != 0 || s.CollectorSendFailed != 0 || s.CollectorQueueSize != 0 || s.LastFlushAt != nil || s.LastError != nil {
		t.Fatal(s)
	}
	var op OperationSummary
	if e := json.Unmarshal([]byte(`{"component":"db","name":"db.driver.execute","count":1,"errors":0,"p50_ms":1,"p95_ms":2,"max_ms":3,"total_ms":4,"trace_id":"","future":true}`), &op); e != nil {
		t.Fatal(e)
	}
	if op.Count != 1 || op.P95MS != 2 {
		t.Fatal(op)
	}
	var point ResourcePoint
	if e := json.Unmarshal([]byte(`{"timestamp":-1,"process":"daemon"}`), &point); e != nil || point.Timestamp != -1 || point.CPUPercent != nil {
		t.Fatal(point, e)
	}
	var suggestion Suggestion
	raw = `{"id":"x","kind":"latency","component":"db","name":"op","count":1,"p50_ms":1,"p95_ms":2,"max_ms":3,"total_ms":4,"threshold_ms":1,"window_hours":24,"observed_at":-1,"action":"inspect","trace_id":"","dismissed":false}`
	if e := json.Unmarshal([]byte(raw), &suggestion); e != nil || suggestion.SelfMS != nil || suggestion.PeakCPUPercent != nil || suggestion.PeakRSSMB != nil {
		t.Fatal(suggestion, e)
	}
	var profile NativeProfile
	if e := json.Unmarshal([]byte(`{"captured_at":-1,"duration_seconds":3,"format":"macos-sampled-stacks","frames":[]}`), &profile); e != nil || profile.CapturedAt != -1 || profile.DurationSeconds != 3 || profile.Frames == nil {
		t.Fatal(profile, e)
	}
	for _, raw := range []string{`{"timestamp":1.0,"process":"daemon"}`, `{"timestamp":9223372036854775808,"process":"daemon"}`, `{"timestamp":0,"process":null}`, `{"timestamp":0,"process":"daemon","cpu_percent":"1"}`} {
		if e := json.Unmarshal([]byte(raw), &point); e == nil {
			t.Fatal(raw)
		}
	}
}
