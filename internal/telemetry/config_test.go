package telemetry

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

const retentionError = "retention must be 1–30 days for traces/logs and 1–90 days for metrics"
const analysisError = "analysis interval, window, limit, sample count or sampling interval is out of range"
const thresholdsError = "telemetry thresholds are out of range"

func TestSourceConfigRequiresFiniteBoundedThresholds(t *testing.T) {
	c := DefaultConfig()
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	c.SlowThresholdMS = math.NaN()
	if e := c.Validate(); e == nil {
		t.Fatal("NaN accepted")
	}
	c.SlowThresholdMS = .01
	if e := c.Validate(); e == nil {
		t.Fatal("subminimum threshold accepted")
	}
	c = DefaultConfig()
	c.AnalysisWindowHours = 25
	if e := c.Validate(); e == nil {
		t.Fatal("window beyond trace retention accepted")
	}
}
func TestConfigDefaultsAndExactValidationMessages(t *testing.T) {
	want := Config{Enabled: false, NativeProfiling: false, TracesDays: 1, LogsDays: 2, MetricsDays: 7, AnalysisIntervalHours: 24, AnalysisWindowHours: 24, SuggestionLimit: 100, SlowThresholdMS: 100, MinSamples: 3, SampleIntervalSecs: 5, CPUSpikePercent: 80, RSSSpikeMB: 256}
	if got := DefaultConfig(); !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
	c, e := DecodeConfig([]byte(`{}`))
	if e != nil || !reflect.DeepEqual(c, want) {
		t.Fatal(c, e)
	}
	for _, tc := range []struct {
		name, want string
		edit       func(*Config)
	}{
		{"traces0", retentionError, func(c *Config) { c.TracesDays = 0 }}, {"traces31", retentionError, func(c *Config) { c.TracesDays = 31 }}, {"logs0", retentionError, func(c *Config) { c.LogsDays = 0 }}, {"logs31", retentionError, func(c *Config) { c.LogsDays = 31 }}, {"metrics0", retentionError, func(c *Config) { c.MetricsDays = 0 }}, {"metrics91", retentionError, func(c *Config) { c.MetricsDays = 91 }},
		{"interval0", analysisError, func(c *Config) { c.AnalysisIntervalHours = 0 }}, {"interval169", analysisError, func(c *Config) { c.AnalysisIntervalHours = 169 }}, {"window0", analysisError, func(c *Config) { c.AnalysisWindowHours = 0 }}, {"window25", analysisError, func(c *Config) { c.AnalysisWindowHours = 25 }}, {"limit0", analysisError, func(c *Config) { c.SuggestionLimit = 0 }}, {"limit101", analysisError, func(c *Config) { c.SuggestionLimit = 101 }}, {"samples0", analysisError, func(c *Config) { c.MinSamples = 0 }}, {"samples10001", analysisError, func(c *Config) { c.MinSamples = 10001 }}, {"sample1", analysisError, func(c *Config) { c.SampleIntervalSecs = 1 }}, {"sample61", analysisError, func(c *Config) { c.SampleIntervalSecs = 61 }},
		{"slowNaN", thresholdsError, func(c *Config) { c.SlowThresholdMS = math.NaN() }}, {"slowInf", thresholdsError, func(c *Config) { c.SlowThresholdMS = math.Inf(1) }}, {"slow0", thresholdsError, func(c *Config) { c.SlowThresholdMS = 0 }}, {"slow60001", thresholdsError, func(c *Config) { c.SlowThresholdMS = 60001 }},
		{"cpuNaN", thresholdsError, func(c *Config) { c.CPUSpikePercent = math.NaN() }}, {"cpu0", thresholdsError, func(c *Config) { c.CPUSpikePercent = 0 }}, {"cpu10001", thresholdsError, func(c *Config) { c.CPUSpikePercent = 10001 }},
		{"rssInf", thresholdsError, func(c *Config) { c.RSSSpikeMB = math.Inf(-1) }}, {"rss15", thresholdsError, func(c *Config) { c.RSSSpikeMB = 15 }}, {"rss65537", thresholdsError, func(c *Config) { c.RSSSpikeMB = 65537 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := DefaultConfig()
			tc.edit(&c)
			if e := c.Validate(); e == nil || e.Error() != tc.want {
				t.Fatal(c, e, tc.want)
			}
		})
	}
	for _, c := range []Config{{TracesDays: 1, LogsDays: 1, MetricsDays: 1, AnalysisIntervalHours: 1, AnalysisWindowHours: 1, SuggestionLimit: 1, SlowThresholdMS: 1, MinSamples: 1, SampleIntervalSecs: 2, CPUSpikePercent: 1, RSSSpikeMB: 16}, {TracesDays: 30, LogsDays: 30, MetricsDays: 90, AnalysisIntervalHours: 168, AnalysisWindowHours: 720, SuggestionLimit: 100, SlowThresholdMS: 60000, MinSamples: 10000, SampleIntervalSecs: 60, CPUSpikePercent: 10000, RSSSpikeMB: 65536}} {
		if e := c.Validate(); e != nil {
			t.Fatal(c, e)
		}
	}
}
func TestConfigStrictTypedSerdeAndEncounterOrder(t *testing.T) {
	for _, raw := range []string{`{"enabled":null}`, `{"enabled":0}`, `{"enabled":"true"}`, `{"traces_days":1.0}`, `{"traces_days":1e0}`, `{"traces_days":-0}`, `{"traces_days":4294967296}`, `{"traces_days":-1}`, `{"traces_days":"1"}`, `{"slow_threshold_ms":"100"}`, `{"slow_threshold_ms":null}`, `{"enabled":true,"enabled":false}`, `{"future":1}`, `{"slow_threshold_ms":1e999}`, `{"future":"\ud800"}`, `{} []`} {
		if c, e := DecodeConfig([]byte(raw)); e == nil {
			t.Fatal(raw, c)
		}
	}
	if _, e := DecodeConfig([]byte(`{"future" [malformed`)); e == nil || !strings.Contains(e.Error(), "unknown field `future`") {
		t.Fatal("unknown key must reject before its value", e)
	}
	if _, e := DecodeConfig([]byte(`{"enabled":false,"enabled" [malformed`)); e == nil || !strings.Contains(e.Error(), "duplicate field `enabled`") {
		t.Fatal(e)
	}
	if _, e := DecodeConfig([]byte(`{"enabled":0,"future" [malformed`)); e == nil || !strings.Contains(e.Error(), "expected a boolean") {
		t.Fatal("typed prefix error lost", e)
	}
	// Deserialization accepts a typed but invalid config; validation remains explicit.
	c, e := DecodeConfig([]byte(`{"traces_days":0,"slow_threshold_ms":1}`))
	if e != nil || c.TracesDays != 0 || c.SlowThresholdMS != 1 || c.LogsDays != 2 {
		t.Fatal(c, e)
	}
	if e := c.Validate(); e == nil || e.Error() != retentionError {
		t.Fatal(e)
	}
	// Derived structs retain positional serde input and default omitted trailing fields.
	c, e = DecodeConfig([]byte(`[true]`))
	if e != nil || !c.Enabled || c.TracesDays != 1 || c.RSSSpikeMB != 256 {
		t.Fatal(c, e)
	}
	c = DefaultConfig()
	b, e := json.Marshal(c)
	if e != nil {
		t.Fatal(e)
	}
	var fields map[string]json.RawMessage
	if e = json.Unmarshal(b, &fields); e != nil {
		t.Fatal(e)
	}
	if string(fields["slow_threshold_ms"]) != "100.0" || string(fields["cpu_spike_percent"]) != "80.0" {
		t.Fatal("source f64 wirekind lost", string(b))
	}
	if string(fields["traces_days"]) != "1" || string(fields["enabled"]) != "false" {
		t.Fatal(string(b))
	}
}
