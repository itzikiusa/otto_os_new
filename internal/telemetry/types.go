// Package telemetry is the instrumentation leaf: typed records, validation,
// explicit contexts and a sink contract. It owns no collector, database or process.
package telemetry

import (
	"encoding/json"
)

type Config struct {
	Enabled               bool    `json:"enabled"`
	NativeProfiling       bool    `json:"native_profiling"`
	TracesDays            uint32  `json:"traces_days"`
	LogsDays              uint32  `json:"logs_days"`
	MetricsDays           uint32  `json:"metrics_days"`
	AnalysisIntervalHours uint32  `json:"analysis_interval_hours"`
	AnalysisWindowHours   uint32  `json:"analysis_window_hours"`
	SuggestionLimit       uint32  `json:"suggestion_limit"`
	SlowThresholdMS       float64 `json:"slow_threshold_ms"`
	MinSamples            uint32  `json:"min_samples"`
	SampleIntervalSecs    uint32  `json:"sample_interval_secs"`
	CPUSpikePercent       float64 `json:"cpu_spike_percent"`
	RSSSpikeMB            float64 `json:"rss_spike_mb"`
}

func (v Config) MarshalJSON() ([]byte, error) { return marshalSource(v) }
func (v *Config) UnmarshalJSON(raw []byte) error {
	fields, e := decodeFields(raw, configSchema, true)
	if e != nil {
		return e
	}
	type plain Config
	var out plain
	out = plain(DefaultConfig())
	if e := decodeSelected(fields, &out); e != nil {
		return e
	}
	*v = Config(out)
	return nil
}

type SpanRecord struct {
	TraceID       string         `json:"trace_id"`
	SpanID        string         `json:"span_id"`
	ParentSpanID  *string        `json:"parent_span_id"`
	Name          string         `json:"name"`
	Component     string         `json:"component"`
	Kind          string         `json:"kind"`
	StartUnixNano uint64         `json:"start_unix_nano"`
	DurationMS    float64        `json:"duration_ms"`
	Status        string         `json:"status"`
	Attributes    map[string]any `json:"attributes"`
}

func (v SpanRecord) MarshalJSON() ([]byte, error) { return marshalSource(v) }
func (v *SpanRecord) UnmarshalJSON(raw []byte) error {
	fields, e := decodeFields(raw, spanRecordSchema, true)
	if e != nil {
		return e
	}
	nano, e := decodeNano(fields["start_unix_nano"])
	if e != nil {
		return e
	}
	fields["start_unix_nano"] = json.RawMessage(formatU64(nano))
	type plain SpanRecord
	var out plain
	if e := decodeSelected(fields, &out); e != nil {
		return e
	}
	if out.Attributes == nil {
		out.Attributes = map[string]any{}
	}
	normalizeValues(out.Attributes)
	*v = SpanRecord(out)
	return nil
}

type Status struct {
	Enabled                  bool    `json:"enabled"`
	CollectorReady           bool    `json:"collector_ready"`
	CollectorVersion         string  `json:"collector_version"`
	Queued                   uint64  `json:"queued"`
	BufferedSamples          uint64  `json:"buffered_samples"`
	Dropped                  uint64  `json:"dropped"`
	Exported                 uint64  `json:"exported"`
	CollectorSendFailed      uint64  `json:"collector_send_failed"`
	CollectorQueueSize       uint64  `json:"collector_queue_size"`
	LastFlushAt              *int64  `json:"last_flush_at"`
	LastError                *string `json:"last_error"`
	LastAnalysisAt           *int64  `json:"last_analysis_at"`
	NextAnalysisAt           *int64  `json:"next_analysis_at"`
	NativeProfilingSupported bool    `json:"native_profiling_supported"`
}

func (v Status) MarshalJSON() ([]byte, error) { return marshalSource(v) }
func (v *Status) UnmarshalJSON(raw []byte) error {
	fields, e := decodeFields(raw, statusSchema, false)
	if e != nil {
		return e
	}
	type plain Status
	var out plain
	if e := decodeSelected(fields, &out); e != nil {
		return e
	}
	*v = Status(out)
	return nil
}

type OperationSummary struct {
	Component string  `json:"component"`
	Name      string  `json:"name"`
	Count     uint64  `json:"count"`
	Errors    uint64  `json:"errors"`
	P50MS     float64 `json:"p50_ms"`
	P95MS     float64 `json:"p95_ms"`
	MaxMS     float64 `json:"max_ms"`
	TotalMS   float64 `json:"total_ms"`
	TraceID   string  `json:"trace_id"`
}

func (v OperationSummary) MarshalJSON() ([]byte, error) { return marshalSource(v) }
func (v *OperationSummary) UnmarshalJSON(raw []byte) error {
	fields, e := decodeFields(raw, operationSummarySchema, false)
	if e != nil {
		return e
	}
	type plain OperationSummary
	var out plain
	if e := decodeSelected(fields, &out); e != nil {
		return e
	}
	*v = OperationSummary(out)
	return nil
}

type ResourcePoint struct {
	Timestamp  int64    `json:"timestamp"`
	Process    string   `json:"process"`
	CPUPercent *float64 `json:"cpu_percent"`
	RSSMB      *float64 `json:"rss_mb"`
	HostLoad   *float64 `json:"host_load"`
}

func (v ResourcePoint) MarshalJSON() ([]byte, error) { return marshalSource(v) }
func (v *ResourcePoint) UnmarshalJSON(raw []byte) error {
	fields, e := decodeFields(raw, resourcePointSchema, false)
	if e != nil {
		return e
	}
	type plain ResourcePoint
	var out plain
	if e := decodeSelected(fields, &out); e != nil {
		return e
	}
	*v = ResourcePoint(out)
	return nil
}

type Overview struct {
	Hours      uint32             `json:"hours"`
	Operations []OperationSummary `json:"operations"`
	Resources  []ResourcePoint    `json:"resources"`
	Status     Status             `json:"status"`
}

func (v Overview) MarshalJSON() ([]byte, error) { return marshalSource(v) }
func (v *Overview) UnmarshalJSON(raw []byte) error {
	fields, e := decodeFields(raw, overviewSchema, false)
	if e != nil {
		return e
	}
	type plain Overview
	var out plain
	if e := decodeSelected(fields, &out); e != nil {
		return e
	}
	*v = Overview(out)
	return nil
}

type Suggestion struct {
	ID             string   `json:"id"`
	Kind           string   `json:"kind"`
	Component      string   `json:"component"`
	Name           string   `json:"name"`
	Count          uint64   `json:"count"`
	P50MS          float64  `json:"p50_ms"`
	P95MS          float64  `json:"p95_ms"`
	MaxMS          float64  `json:"max_ms"`
	TotalMS        float64  `json:"total_ms"`
	SelfMS         *float64 `json:"self_ms"`
	ThresholdMS    float64  `json:"threshold_ms"`
	WindowHours    uint32   `json:"window_hours"`
	ObservedAt     int64    `json:"observed_at"`
	Action         string   `json:"action"`
	TraceID        string   `json:"trace_id"`
	Dismissed      bool     `json:"dismissed"`
	PeakCPUPercent *float64 `json:"peak_cpu_percent"`
	PeakRSSMB      *float64 `json:"peak_rss_mb"`
}

func (v Suggestion) MarshalJSON() ([]byte, error) { return marshalSource(v) }
func (v *Suggestion) UnmarshalJSON(raw []byte) error {
	fields, e := decodeFields(raw, suggestionSchema, false)
	if e != nil {
		return e
	}
	type plain Suggestion
	var out plain
	if e := decodeSelected(fields, &out); e != nil {
		return e
	}
	*v = Suggestion(out)
	return nil
}

type NativeProfile struct {
	CapturedAt      int64    `json:"captured_at"`
	DurationSeconds uint32   `json:"duration_seconds"`
	Format          string   `json:"format"`
	Frames          []string `json:"frames"`
}

func (v NativeProfile) MarshalJSON() ([]byte, error) { return marshalSource(v) }
func (v *NativeProfile) UnmarshalJSON(raw []byte) error {
	fields, e := decodeFields(raw, nativeProfileSchema, false)
	if e != nil {
		return e
	}
	type plain NativeProfile
	var out plain
	if e := decodeSelected(fields, &out); e != nil {
		return e
	}
	*v = NativeProfile(out)
	return nil
}
