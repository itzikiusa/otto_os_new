package telemetrycollector

import (
	"fmt"
	"otto/internal/telemetry"
	"strconv"
	"strings"
)

func schemaStatements(c telemetry.Config) []string {
	out := []string{fmt.Sprintf("CREATE TABLE IF NOT EXISTS otto_telemetry.operation_minutes (minute DateTime, component LowCardinality(String), name LowCardinality(String), calls AggregateFunction(count), errors AggregateFunction(sum, UInt64), duration AggregateFunction(sum, Float64), maximum AggregateFunction(max, Float64), quantiles AggregateFunction(quantilesTDigest(0.5,0.95), Float64), trace AggregateFunction(argMax, String, UInt64)) ENGINE=AggregatingMergeTree ORDER BY (component,name,minute) PARTITION BY toDate(minute) TTL minute + INTERVAL %d DAY", c.TracesDays), "CREATE MATERIALIZED VIEW IF NOT EXISTS otto_telemetry.operation_minutes_mv TO otto_telemetry.operation_minutes AS SELECT toStartOfMinute(Timestamp) minute, SpanAttributes['otto.component'] component, SpanName name, countState() calls, sumState(toUInt64(StatusCode='Error')) errors, sumState(toFloat64(Duration)/1e6) duration, maxState(toFloat64(Duration)/1e6) maximum, quantilesTDigestState(0.5,0.95)(toFloat64(Duration)/1e6) quantiles, argMaxState(TraceId,Duration) trace FROM otto_telemetry.otel_traces GROUP BY minute,component,name", fmt.Sprintf("CREATE TABLE IF NOT EXISTS otto_telemetry.resource_minutes (minute DateTime, process LowCardinality(String), metric LowCardinality(String), value AggregateFunction(max, Float64)) ENGINE=AggregatingMergeTree ORDER BY (metric,process,minute) PARTITION BY toDate(minute) TTL minute + INTERVAL %d DAY", c.MetricsDays), "CREATE MATERIALIZED VIEW IF NOT EXISTS otto_telemetry.resource_minutes_mv TO otto_telemetry.resource_minutes AS SELECT toStartOfMinute(TimeUnix) minute, Attributes['otto.process'] process, MetricName metric, maxState(Value) value FROM otto_telemetry.otel_metrics_gauge GROUP BY minute,process,metric", fmt.Sprintf("CREATE TABLE IF NOT EXISTS otto_telemetry.spike_minutes (minute DateTime, process LowCardinality(String), calls AggregateFunction(count), cpu AggregateFunction(max, Float64), rss AggregateFunction(max, Float64)) ENGINE=AggregatingMergeTree ORDER BY (process,minute) PARTITION BY toDate(minute) TTL minute + INTERVAL %d DAY", c.LogsDays), "CREATE MATERIALIZED VIEW IF NOT EXISTS otto_telemetry.spike_minutes_mv TO otto_telemetry.spike_minutes AS SELECT toStartOfMinute(Timestamp) minute, LogAttributes['otto.process'] process,countState() calls,maxState(toFloat64OrZero(LogAttributes['otto.cpu.percent'])) cpu,maxState(toFloat64OrZero(LogAttributes['otto.rss.mb'])) rss FROM otto_telemetry.otel_logs WHERE Body='resource.spike' GROUP BY minute,process"}
	for _, x := range []struct {
		table, column string
		days          uint32
	}{{"otel_traces", "Timestamp", c.TracesDays}, {"otel_traces_trace_id_ts", "Start", c.TracesDays}, {"otel_logs", "Timestamp", c.LogsDays}, {"otel_metrics_gauge", "TimeUnix", c.MetricsDays}, {"otel_metrics_sum", "TimeUnix", c.MetricsDays}, {"otel_metrics_histogram", "TimeUnix", c.MetricsDays}, {"otel_metrics_exponential_histogram", "TimeUnix", c.MetricsDays}, {"otel_metrics_summary", "TimeUnix", c.MetricsDays}, {"operation_minutes", "minute", c.TracesDays}, {"resource_minutes", "minute", c.MetricsDays}, {"spike_minutes", "minute", c.LogsDays}} {
		out = append(out, fmt.Sprintf("ALTER TABLE otto_telemetry.%s MODIFY TTL toDateTime(%s) + INTERVAL %d DAY SETTINGS materialize_ttl_after_modify=0", x.table, x.column, x.days))
	}
	return out
}
func operationsSQL(hours uint32) string {
	return fmt.Sprintf("SELECT component,name,countMerge(calls) count,sumMerge(errors) errors,sumMerge(duration) total_ms,maxMerge(maximum) max_ms,quantilesTDigestMerge(0.5,0.95)(quantiles)[1] p50_ms,quantilesTDigestMerge(0.5,0.95)(quantiles)[2] p95_ms,argMaxMerge(trace) trace_id FROM otto_telemetry.operation_minutes WHERE minute >= now()-INTERVAL %d HOUR GROUP BY component,name ORDER BY total_ms DESC LIMIT 1000 SETTINGS max_execution_time=5,max_memory_usage=134217728", hours)
}
func resourcesSQL(hours uint32) string {
	interval := max(uint64(1), (uint64(hours)*60+1439)/1440)
	return fmt.Sprintf("SELECT toUnixTimestamp(toStartOfInterval(minute,INTERVAL %d MINUTE)) timestamp,process,metric,maxMerge(value) value FROM otto_telemetry.resource_minutes WHERE minute>=now()-INTERVAL %d HOUR GROUP BY timestamp,process,metric ORDER BY timestamp LIMIT 23040 SETTINGS max_execution_time=5,max_memory_usage=134217728", interval, hours)
}
func selfTimesSQL(c telemetry.Config) string {
	return fmt.Sprintf("SELECT p.SpanAttributes['otto.component'] component,p.SpanName name,sum(greatest(toFloat64(p.Duration)-toFloat64(k.child),0))/1e6 self_ms FROM otto_telemetry.otel_traces p LEFT JOIN (SELECT TraceId,ParentSpanId,sum(Duration) child FROM otto_telemetry.otel_traces WHERE Timestamp>=now()-INTERVAL %d HOUR AND ParentSpanId!='' GROUP BY TraceId,ParentSpanId) k ON k.TraceId=p.TraceId AND k.ParentSpanId=p.SpanId WHERE p.Timestamp>=now()-INTERVAL %d HOUR GROUP BY component,name LIMIT 10000 SETTINGS max_execution_time=10,max_memory_usage=268435456,join_use_nulls=0", c.AnalysisWindowHours, c.AnalysisWindowHours)
}
func traceSQL(id string, days uint32) string {
	return fmt.Sprintf("SELECT TraceId,SpanId,ParentSpanId,SpanName,SpanKind,SpanAttributes,StatusCode,toUnixTimestamp64Nano(Timestamp) started,Duration FROM otto_telemetry.otel_traces WHERE TraceId='%s' AND Timestamp>=(SELECT min(Start) FROM otto_telemetry.otel_traces_trace_id_ts WHERE TraceId='%s') AND Timestamp<=(SELECT max(End)+1 FROM otto_telemetry.otel_traces_trace_id_ts WHERE TraceId='%s') AND Timestamp>=now()-INTERVAL %d DAY ORDER BY Timestamp LIMIT 1000 SETTINGS max_execution_time=5,max_memory_usage=67108864", id, id, id, days)
}
func slowOperationsSQL(c telemetry.Config) string {
	return strings.Replace(operationsSQL(c.AnalysisWindowHours), "ORDER BY total_ms DESC LIMIT 1000", fmt.Sprintf("HAVING count >= %d AND p95_ms >= %s ORDER BY total_ms DESC LIMIT 500", c.MinSamples, strconv.FormatFloat(c.SlowThresholdMS, 'f', -1, 64)), 1)
}
