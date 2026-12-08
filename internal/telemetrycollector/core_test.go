package telemetrycollector

import (
	"otto/internal/telemetry"
	"strings"
	"testing"
	"time"
)

func TestSourceFlushWaitsForIntervalAndWakesOnlyWhenUrgent(t *testing.T) {
	minute := time.Minute
	if due, _ := flushDecision(false, false, nil, 0); due {
		t.Fatal("empty flush")
	}
	check := func(age *time.Duration, q int, requested, wantDue, wantWake bool) {
		t.Helper()
		due, wake := flushDecision(true, requested, age, q)
		if due != wantDue || wake != wantWake {
			t.Fatal(due, wake, age, q)
		}
	}
	check(nil, 1, false, true, true)
	check(&minute, 10, false, false, false)
	six := 6 * minute
	check(&six, 10, false, true, false)
	thirtyone := 31 * minute
	check(&thirtyone, 10, false, true, true)
	check(&minute, queueLimit*3/4, false, true, true)
	check(&minute, 1, true, true, true)
}
func TestSourceResourceSamplesCollapseToBoundedPerMinuteMaxima(t *testing.T) {
	b := newPointBuffer()
	point := func(ts int64, cpu float64, rss *float64) telemetry.ResourcePoint {
		return telemetry.ResourcePoint{Timestamp: ts, Process: "daemon", CPUPercent: &cpu, RSSMB: rss}
	}
	rss := 100.0
	b.merge(point(120, 5, &rss))
	b.merge(point(150, 40, nil))
	rss = 90
	b.merge(point(179, 10, &rss))
	rss = 1
	b.merge(point(180, 1, &rss))
	if len(b.points) != 2 {
		t.Fatal(len(b.points))
	}
	first := b.points[pointKey{120, "daemon"}]
	if first.CPUPercent == nil || *first.CPUPercent != 40 {
		t.Fatal(first)
	}
	if first.RSSMB == nil || *first.RSSMB != 100 {
		t.Fatal(first)
	}
	for minute := int64(0); minute < pointLimit+5; minute++ {
		b.merge(point(10000+minute*60, 1, nil))
	}
	if len(b.points) != pointLimit {
		t.Fatal(len(b.points))
	}
	if b.dropped != 7 {
		t.Fatal(b.dropped)
	}
	if _, ok := b.points[pointKey{120, "daemon"}]; ok {
		t.Fatal("oldest not evicted")
	}
}
func TestSourceCollectorExporterStatsParseFailuresAndQueueDepth(t *testing.T) {
	text := "# HELP otelcol_exporter_queue_size Current size\notelcol_exporter_queue_size{exporter=\"clickhouse/traces\",data_type=\"traces\"} 12\notelcol_exporter_queue_size{exporter=\"clickhouse/logs\",data_type=\"logs\"} 3\notelcol_exporter_send_failed_spans_total{exporter=\"clickhouse/traces\"} 7\notelcol_exporter_send_failed_log_records_total{exporter=\"clickhouse/logs\"} 1\notelcol_exporter_sent_spans_total{exporter=\"clickhouse/traces\"} 900\n"
	got := parseExporterStats(text)
	if got == nil || *got != (exporterStats{SendFailed: 8, QueueSize: 15, SentSpans: 900, FailedSpans: 7}) {
		t.Fatal(got)
	}
	if parseExporterStats("# nothing yet\n") != nil {
		t.Fatal("invented counters")
	}
}
func TestSourceDrainSettlementNeverClaimsUnconfirmedExports(t *testing.T) {
	stalled := settle(&exporterStats{QueueSize: 40}, 40)
	if stalled.Exported != 0 {
		t.Fatal(stalled)
	}
	if stalled.Failed != 40 {
		t.Fatal(stalled)
	}
	if stalled.Error == nil || !strings.Contains(*stalled.Error, "40") {
		t.Fatal(stalled)
	}
	unknown := settle(nil, 12)
	if unknown.Exported != 0 || unknown.Failed != 12 {
		t.Fatal(unknown)
	}
	if unknown.Error == nil {
		t.Fatal(unknown)
	}
	partial := settle(&exporterStats{SendFailed: 3, FailedSpans: 3, SentSpans: 7}, 10)
	if partial.Exported != 7 || partial.Failed != 3 {
		t.Fatal(partial)
	}
	if partial.Error == nil {
		t.Fatal(partial)
	}
	retry := exporterStats{SentSpans: 6}
	if drained(retry, 10) {
		t.Fatal("retry not settled")
	}
	middle := settle(&retry, 10)
	if middle.Exported != 6 || middle.Failed != 4 {
		t.Fatal(middle)
	}
	if middle.Error == nil || !strings.Contains(*middle.Error, "4") {
		t.Fatal(middle)
	}
	done := exporterStats{SentSpans: 10}
	if !drained(done, 10) {
		t.Fatal("settled counters")
	}
	clean := settle(&done, 10)
	if clean.Exported != 10 || clean.Failed != 0 || clean.Error != nil {
		t.Fatal(clean)
	}
}
