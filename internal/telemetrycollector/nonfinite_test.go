package telemetrycollector

import (
	"encoding/json"
	"math"
	"otto/internal/telemetry"
	"strings"
	"testing"
)

// Source merge_point uses Rust f64::max: one NaN never hides a finite sample.
func TestResourceMaximumFiniteWinsOverNaNInBothOrders(t *testing.T) {
	for _, nanFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "finite-first", true: "nan-first"}[nanFirst], func(t *testing.T) {
			nan, finite := math.NaN(), 42.5
			a, b := &finite, &nan
			if nanFirst {
				a, b = b, a
			}
			got := maxOptional(a, b)
			if got == nil || *got != finite {
				t.Fatal("finite sample lost", got)
			}
			buffer := newPointBuffer()
			for _, value := range []*float64{a, b} {
				buffer.merge(telemetry.ResourcePoint{Timestamp: 120, Process: "daemon", CPUPercent: value, RSSMB: value, HostLoad: value})
			}
			p := buffer.points[pointKey{120, "daemon"}]
			for _, value := range []*float64{p.CPUPercent, p.RSSMB, p.HostLoad} {
				if value == nil || *value != finite {
					t.Fatal("minute maximum lost finite sample", p)
				}
			}
		})
	}
}

// serde_json::json! emits null for nonfinite f64, including optional Some(NaN).
// Keep the metric/spike field; absence is a separate source behavior.
func TestOTLPResourceNonfiniteValuesBecomeJSONNullAndFiniteRemainNumbers(t *testing.T) {
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 42.5} {
		point := telemetry.ResourcePoint{Timestamp: 120, Process: "daemon", CPUPercent: &value, RSSMB: &value, HostLoad: &value}
		for _, item := range []struct {
			name  string
			body  map[string]any
			field string
		}{{"metrics", otlpMetrics([]telemetry.ResourcePoint{point}), "asDouble"}, {"spike", otlpSpike(point), "doubleValue"}} {
			raw, err := json.Marshal(item.body)
			if err != nil {
				t.Fatalf("%s cannot encode source resource %v: %v", item.name, value, err)
			}
			want := `"` + item.field + `":42.5`
			if math.IsNaN(value) || math.IsInf(value, 0) {
				want = `"` + item.field + `":null`
			}
			if !strings.Contains(string(raw), want) {
				t.Fatal(item.name, string(raw), want)
			}
		}
	}
	nan := math.NaN()
	got := maxOptional(&nan, &nan)
	if got == nil || !math.IsNaN(*got) {
		t.Fatal("both-NaN must remain a present nonfinite value")
	}
}
