package telemetrycollector

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/telemetry"
)

type runMetricPoint struct {
	StartTimeUnixNano string
	TimeUnixNano      string
	Count             string
	Sum               float64
	Min               float64
	Max               float64
	ExplicitBounds    []float64
	BucketCounts      []string
	Attributes        []pageSignalAttribute
}

func workflowMetricPoints(t *testing.T, raw []byte) []runMetricPoint {
	t.Helper()
	var payload struct {
		ResourceMetrics []struct {
			ScopeMetrics []struct {
				Scope   struct{ Name string }
				Metrics []struct {
					Name, Unit string
					Histogram  struct {
						AggregationTemporality int
						DataPoints             []runMetricPoint
					}
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.ResourceMetrics) != 1 || len(payload.ResourceMetrics[0].ScopeMetrics) != 1 {
		t.Fatal("expected one Workflow scope")
	}
	scope := payload.ResourceMetrics[0].ScopeMetrics[0]
	if scope.Scope.Name != "otto.workflows" || len(scope.Metrics) != 1 {
		t.Fatal("expected one instrument for workflow terminal duration and its count")
	}
	metric := scope.Metrics[0]
	if metric.Name != "otto.workflows.run.duration" || metric.Unit != "ms" || metric.Histogram.AggregationTemporality != 1 {
		t.Fatal("wrong Workflow delta histogram contract")
	}
	return metric.Histogram.DataPoints
}

func TestWorkflowRunRawHistogramConsentProvenanceAndOverviewSource(t *testing.T) {
	ctx := context.Background()
	s := coreService(t)
	off, on := s.Config(), s.Config()
	on.Enabled = true
	configure := func(c telemetry.Config) {
		t.Helper()
		if err := s.Configure(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	parent := telemetry.NewSpanRecord("http.post.workflows..id..run", "workflows", 0)
	parent.Attributes["private-fixture"] = "private-input-marker"
	scope := telemetry.Scope(ctx, s, parent)
	makeTerminal := func() func(string) {
		t.Helper()
		got := telemetry.CaptureDeferredSpan(scope, "workflows.run").Start()
		if got == nil {
			t.Fatal("admitted deferred observation was not available")
		}
		return got
	}
	if telemetry.CaptureDeferredSpan(scope, "workflows.run") != nil {
		t.Fatal("instrumentation admitted while disabled")
	}
	configure(on)
	stale := makeTerminal()
	makeTerminal()("error")
	configure(off)
	configure(on)
	stale("error")
	if d := s.Status().Queued; d != 0 {
		t.Fatalf("old consent contributed %d observations", d)
	}

	var mu sync.Mutex
	var metrics [][]byte
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/metrics" {
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		metrics = append(metrics, raw)
		mu.Unlock()
	}))
	t.Cleanup(peer.Close)
	export := func(want uint64) {
		t.Helper()
		if n, err := s.exportBuffered(ctx, peer.URL); err != nil || n != want {
			t.Fatalf("accepted %d spans, want %d: %v", n, want, err)
		}
	}
	export(0)
	direct := telemetry.NewSpanRecord("workflows.run", "workflows", 9)
	direct.TraceID, direct.ParentSpanID = parent.TraceID, &parent.SpanID
	if !s.TryRecord(direct) || !s.TryRecordUI(direct) {
		t.Fatal("lookalike trace control was not admitted")
	}
	s.RecordDuringConsent()(direct)
	export(3)
	mu.Lock()
	before := len(metrics)
	mu.Unlock()
	if before != 0 {
		t.Fatal("a disabled, revoked or unprovenanced span exported a raw operation metric")
	}

	for _, status := range []string{"ok", "ok", "error", "cancelled"} {
		run := makeTerminal()
		run(status)
		run(status)
	}
	export(4)
	makeTerminal()("ok")
	export(1)
	mu.Lock()
	got := append([][]byte(nil), metrics...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("got %d batches, want 2", len(got))
	}
	for _, raw := range got {
		for _, value := range []string{parent.TraceID, parent.SpanID, "private-input-marker", "traceId", "spanId", "exemplars"} {
			if strings.Contains(string(raw), value) {
				t.Fatal("the raw operation histogram contains private or correlated data")
			}
		}
	}
	points, next := workflowMetricPoints(t, got[0]), workflowMetricPoints(t, got[1])
	if len(points) != 3 || len(next) != 1 {
		t.Fatal("expected one bounded point per actual terminal outcome")
	}
	want := []struct{ status, count string }{{"ok", "2"}, {"error", "1"}, {"cancelled", "1"}}
	for i, point := range points {
		attrs := point.Attributes
		if len(attrs) != 2 || attrs[0].Key != "otto.component" || attrs[0].Value.StringValue != "workflows" ||
			attrs[1].Key != "otto.status" || attrs[1].Value.StringValue != want[i].status || point.Count != want[i].count {
			t.Fatal("unexpected raw label or histogram count")
		}
		if !slices.IsSorted(point.ExplicitBounds) || len(point.BucketCounts) != len(point.ExplicitBounds)+1 || point.Sum < 0 {
			t.Fatal("invalid duration histogram")
		}
		var count uint64
		for _, value := range point.BucketCounts {
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			count += n
		}
		if strconv.FormatUint(count, 10) != point.Count || point.StartTimeUnixNano != points[0].StartTimeUnixNano ||
			point.TimeUnixNano != points[0].TimeUnixNano {
			t.Fatal("histogram count was not conserved across the interval")
		}
		if point.Min < 0 || point.Min > point.Max || point.Max > point.Sum || point.Sum > point.Max*float64(count) {
			t.Fatal("invalid minimum, maximum or sum in milliseconds")
		}
	}
	oldEnd, err := strconv.ParseUint(points[0].TimeUnixNano, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	newEnd, err := strconv.ParseUint(next[0].TimeUnixNano, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if next[0].StartTimeUnixNano != points[0].TimeUnixNano || newEnd <= oldEnd || next[0].Count != "1" {
		t.Fatal("successive delta windows overlap or repeat samples")
	}
	found := false
	for _, statement := range schemaStatements(on) {
		if strings.Contains(statement, "CREATE MATERIALIZED VIEW IF NOT EXISTS otto_telemetry.operation_minutes_mv") {
			found = strings.Contains(statement, "FROM otto_telemetry.otel_traces") &&
				!strings.Contains(statement, "otel_metrics_")
		}
	}
	query := operationsSQL(1)
	if !found || !strings.Contains(query, "FROM otto_telemetry.operation_minutes ") ||
		strings.Contains(query, "otel_metrics_") {
		t.Fatal("the Diagnostics overview could double-count raw and span-derived operations")
	}
}

func TestWorkflowRunRawHistogramPartialAckDoesNotReplay(t *testing.T) {
	ctx := context.Background()
	s := coreService(t)
	on := s.Config()
	on.Enabled = true
	if err := s.Configure(ctx, on); err != nil {
		t.Fatal(err)
	}
	parent := telemetry.NewSpanRecord("http.post.workflows..id..run", "workflows", 0)
	scope := telemetry.Scope(ctx, s, parent)
	done := telemetry.CaptureDeferredSpan(scope, "workflows.run").Start()
	done("ok")

	var mu sync.Mutex
	var got []string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.URL.Path)
		if len(got) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		if r.URL.Path == "/v1/metrics" {
			_, _ = w.Write([]byte("{\"partialSuccess\":{\"rejectedDataPoints\":\"1\"}}"))
		}
	}))
	t.Cleanup(peer.Close)
	timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if accepted, err := s.exportBuffered(timeout, peer.URL); err != nil || accepted != 1 {
		t.Fatalf("accepted %d want 1: %v", accepted, err)
	}
	if accepted, err := s.exportBuffered(timeout, peer.URL); err != nil || accepted != 0 {
		t.Fatalf("accepted %d want 0: %v", accepted, err)
	}
	mu.Lock()
	want := []string{"/v1/traces", "/v1/traces", "/v1/metrics"}
	identical := slices.Equal(got, want)
	mu.Unlock()
	if !identical || s.Status().Dropped != 1 || s.Status().Queued != 0 {
		t.Fatal("a delta with a partial acknowledgment replayed or altered trace retry/accounting")
	}
}

func TestWorkflowRunRawHistogramStopsAtRevokedExportEpoch(t *testing.T) {
	ctx := context.Background()
	s := coreService(t)
	off, on := s.Config(), s.Config()
	on.Enabled = true
	if err := s.Configure(ctx, on); err != nil {
		t.Fatal(err)
	}
	parent := telemetry.NewSpanRecord("http.post.workflows..id..run", "workflows", 0)
	scope := telemetry.Scope(ctx, s, parent)
	telemetry.CaptureDeferredSpan(scope, "workflows.run").Start()("error")
	var mu sync.Mutex
	var routes []string
	reconfigured := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		routes = append(routes, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/v1/logs" {
			if err := s.Configure(ctx, off); err != nil {
				t.Error(err)
			}
			if err := s.Configure(ctx, on); err != nil {
				t.Error(err)
			}
			close(reconfigured)
		}
	}))
	t.Cleanup(peer.Close)
	if count, err := s.exportBuffered(ctx, peer.URL); err != nil || count != 1 {
		t.Fatalf("the accepted trace changed: %d %v", count, err)
	}
	select {
	case <-reconfigured:
	case <-time.After(5 * time.Second):
		t.Fatal("collector never reached the consent boundary before metrics")
	}
	mu.Lock()
	want := slices.Equal(routes, []string{"/v1/traces", "/v1/logs"})
	mu.Unlock()
	if !want || s.Status().Queued != 0 {
		t.Fatal("revoking consent between signals exported or requeued a raw metric")
	}
}
