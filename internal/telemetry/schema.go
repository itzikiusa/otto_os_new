package telemetry

import "otto/internal/serdejson"

var configSchema = serdejson.Schema{Name: "TelemetryConfig", Fields: []serdejson.Field{
	{Name: "enabled", Kind: serdejson.Bool, Default: true},
	{Name: "native_profiling", Kind: serdejson.Bool, Default: true},
	{Name: "traces_days", Kind: serdejson.Uint32, Default: true},
	{Name: "logs_days", Kind: serdejson.Uint32, Default: true},
	{Name: "metrics_days", Kind: serdejson.Uint32, Default: true},
	{Name: "analysis_interval_hours", Kind: serdejson.Uint32, Default: true},
	{Name: "analysis_window_hours", Kind: serdejson.Uint32, Default: true},
	{Name: "suggestion_limit", Kind: serdejson.Uint32, Default: true},
	{Name: "slow_threshold_ms", Kind: serdejson.Float64, Default: true},
	{Name: "min_samples", Kind: serdejson.Uint32, Default: true},
	{Name: "sample_interval_secs", Kind: serdejson.Uint32, Default: true},
	{Name: "cpu_spike_percent", Kind: serdejson.Float64, Default: true},
	{Name: "rss_spike_mb", Kind: serdejson.Float64, Default: true},
}}
var spanRecordSchema = serdejson.Schema{Name: "SpanRecord", Fields: []serdejson.Field{
	{Name: "trace_id", Kind: serdejson.String, Required: true},
	{Name: "span_id", Kind: serdejson.String, Required: true},
	{Name: "parent_span_id", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "component", Kind: serdejson.String, Required: true},
	{Name: "kind", Kind: serdejson.String, Required: true},
	{Name: "start_unix_nano", Kind: serdejson.Value, Validate: validateNano, Required: true},
	{Name: "duration_ms", Kind: serdejson.Float64, Required: true},
	{Name: "status", Kind: serdejson.String, Required: true},
	{Name: "attributes", Kind: serdejson.Map, Element: &serdejson.Field{Kind: serdejson.Value}, Default: true},
}}
var statusSchema = serdejson.Schema{Name: "TelemetryStatus", Fields: []serdejson.Field{
	{Name: "enabled", Kind: serdejson.Bool, Required: true},
	{Name: "collector_ready", Kind: serdejson.Bool, Required: true},
	{Name: "collector_version", Kind: serdejson.String, Required: true},
	{Name: "queued", Kind: serdejson.Usize, Required: true},
	{Name: "buffered_samples", Kind: serdejson.Usize, Default: true},
	{Name: "dropped", Kind: serdejson.Uint64, Required: true},
	{Name: "exported", Kind: serdejson.Uint64, Required: true},
	{Name: "collector_send_failed", Kind: serdejson.Uint64, Default: true},
	{Name: "collector_queue_size", Kind: serdejson.Uint64, Default: true},
	{Name: "last_flush_at", Kind: serdejson.Int64, Nullable: true, Default: true},
	{Name: "last_error", Kind: serdejson.String, Nullable: true},
	{Name: "last_analysis_at", Kind: serdejson.Int64, Nullable: true},
	{Name: "next_analysis_at", Kind: serdejson.Int64, Nullable: true},
	{Name: "native_profiling_supported", Kind: serdejson.Bool, Required: true},
}}
var operationSummarySchema = serdejson.Schema{Name: "OperationSummary", Fields: []serdejson.Field{
	{Name: "component", Kind: serdejson.String, Required: true},
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "count", Kind: serdejson.Uint64, Required: true},
	{Name: "errors", Kind: serdejson.Uint64, Required: true},
	{Name: "p50_ms", Kind: serdejson.Float64, Required: true},
	{Name: "p95_ms", Kind: serdejson.Float64, Required: true},
	{Name: "max_ms", Kind: serdejson.Float64, Required: true},
	{Name: "total_ms", Kind: serdejson.Float64, Required: true},
	{Name: "trace_id", Kind: serdejson.String, Required: true},
}}
var resourcePointSchema = serdejson.Schema{Name: "ResourcePoint", Fields: []serdejson.Field{
	{Name: "timestamp", Kind: serdejson.Int64, Required: true},
	{Name: "process", Kind: serdejson.String, Required: true},
	{Name: "cpu_percent", Kind: serdejson.Float64, Nullable: true},
	{Name: "rss_mb", Kind: serdejson.Float64, Nullable: true},
	{Name: "host_load", Kind: serdejson.Float64, Nullable: true},
}}
var overviewSchema = serdejson.Schema{Name: "TelemetryOverview", Fields: []serdejson.Field{
	{Name: "hours", Kind: serdejson.Uint32, Required: true},
	{Name: "operations", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &operationSummarySchema}, Required: true},
	{Name: "resources", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &resourcePointSchema}, Required: true},
	{Name: "status", Kind: serdejson.Struct, Schema: &statusSchema, Required: true},
}}
var suggestionSchema = serdejson.Schema{Name: "Suggestion", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true},
	{Name: "kind", Kind: serdejson.String, Required: true},
	{Name: "component", Kind: serdejson.String, Required: true},
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "count", Kind: serdejson.Uint64, Required: true},
	{Name: "p50_ms", Kind: serdejson.Float64, Required: true},
	{Name: "p95_ms", Kind: serdejson.Float64, Required: true},
	{Name: "max_ms", Kind: serdejson.Float64, Required: true},
	{Name: "total_ms", Kind: serdejson.Float64, Required: true},
	{Name: "self_ms", Kind: serdejson.Float64, Nullable: true, Default: true},
	{Name: "threshold_ms", Kind: serdejson.Float64, Required: true},
	{Name: "window_hours", Kind: serdejson.Uint32, Required: true},
	{Name: "observed_at", Kind: serdejson.Int64, Required: true},
	{Name: "action", Kind: serdejson.String, Required: true},
	{Name: "trace_id", Kind: serdejson.String, Required: true},
	{Name: "dismissed", Kind: serdejson.Bool, Required: true},
	{Name: "peak_cpu_percent", Kind: serdejson.Float64, Nullable: true},
	{Name: "peak_rss_mb", Kind: serdejson.Float64, Nullable: true},
}}
var nativeProfileSchema = serdejson.Schema{Name: "NativeProfile", Fields: []serdejson.Field{
	{Name: "captured_at", Kind: serdejson.Int64, Required: true},
	{Name: "duration_seconds", Kind: serdejson.Uint32, Required: true},
	{Name: "format", Kind: serdejson.String, Required: true},
	{Name: "frames", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Required: true},
}}
