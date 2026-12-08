package telemetrycollector

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"testing"

	"otto/internal/telemetry"
)

type pagePaintFixture struct {
	Samples []struct {
		Package    string
		Route      string
		Component  string
		DurationMS float64 `json:"duration_ms"`
	}
}

func TestPagePaintExportForEveryInstalledSidebarRoute(t *testing.T) {
	raw, err := os.ReadFile("testdata/ui-page-paints.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture pagePaintFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	routes := map[string]bool{}
	packages := map[string]bool{}
	components := map[string]int{}
	for _, sample := range fixture.Samples {
		if routes[sample.Route] {
			t.Fatalf("duplicate qualified sidebar route %s", sample.Route)
		}
		routes[sample.Route] = true
		packages[sample.Package] = true
		components[sample.Component]++
	}
	if len(routes) != 26 || len(packages) != 21 || components["ide"] != 2 {
		t.Fatalf("incomplete qualified receipt: %d routes, %d packages, %v", len(routes), len(packages), components)
	}

	s := coreService(t)
	ctx := context.Background()
	var mu sync.Mutex
	posts := map[string][][]byte{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		posts[r.URL.Path] = append(posts[r.URL.Path], body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(peer.Close)

	record := func(want bool) {
		t.Helper()
		for _, sample := range fixture.Samples {
			span := telemetry.NewSpanRecord("ui.render", sample.Component, sample.DurationMS)
			span.Attributes = map[string]any{"otto.route": "/" + sample.Component, "otto.phase": "render", "otto.device": "desktop"}
			if got := s.TryRecordUI(span); got != want {
				t.Fatalf("admit %s = %t, want %t", sample.Route, got, want)
			}
		}
	}
	flushEmpty := func() {
		t.Helper()
		accepted, err := s.exportBuffered(ctx, peer.URL)
		status := s.Status()
		mu.Lock()
		defer mu.Unlock()
		if accepted != 0 || err != nil || len(posts) != 0 ||
			status.Queued != 0 || status.BufferedSamples != 0 || status.Exported != 0 {
			t.Fatalf("disabled or revoked consent exported signals: accepted %d, paths %d, error %v; status %+v",
				accepted, len(posts), err, status)
		}
	}
	record(false)
	flushEmpty()
	cfg := s.Config()
	cfg.Enabled = true
	if err := s.Configure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	record(true)
	if err := s.Configure(ctx, telemetry.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if err := s.Configure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	flushEmpty()
	record(true)

	// These remain trace-only. An unrelated producer cannot opt into the page
	// signals just by choosing the same operation name.
	s.TryRecord(telemetry.NewSpanRecord("ui.render", "non-browser-label", 1))
	s.TryRecordUI(telemetry.NewSpanRecord("ui.navigation", "home", 1))
	cancelled := telemetry.NewSpanRecord("ui.render", "home", 1)
	cancelled.Status = "cancelled"
	s.TryRecordUI(cancelled)
	badPaint := telemetry.NewSpanRecord("ui.render", "home", 1)
	badPaint.Status = "error"
	s.TryRecordUI(badPaint)
	wantTraces := uint64(len(routes) + 4)
	if accepted, err := s.exportBuffered(ctx, peer.URL); err != nil || accepted != wantTraces {
		t.Fatalf("trace acceptance changed: accepted %d want %d error %v", accepted, wantTraces, err)
	}
	mu.Lock()
	defer mu.Unlock()
	for signal, want := range map[string]int{"traces": 1, "metrics": 1, "logs": 2} {
		if got := len(posts["/v1/"+signal]); got != want {
			t.Fatalf("want %d %s batches for all routes, got %d", want, signal, got)
		}
	}
	if queued := s.Status().Queued; queued != 0 {
		t.Fatalf("accepted batch left %d queued spans", queued)
	}
	checkPagePaintMetrics(t, posts["/v1/metrics"][0], fixture)
	oldErrorBatch, err := json.Marshal(otlpErrors([]telemetry.SpanRecord{badPaint}))
	if err != nil || !bytes.Equal(posts["/v1/logs"][0], oldErrorBatch) {
		t.Fatalf("legacy error batch changed: %s (%v)", posts["/v1/logs"][0], err)
	}
	checkPagePaintLogs(t, posts["/v1/logs"][1], fixture)
}

func TestPagePaintSignalsDoNotRepeatAfterTraceRetry(t *testing.T) {
	for _, revokeAfterMetric := range []bool{false, true} {
		name := "partial_or_failed_ack"
		if revokeAfterMetric {
			name = "revoked_between_signals"
		}
		t.Run(name, func(t *testing.T) {
			s := coreService(t)
			ctx := context.Background()
			cfg := s.Config()
			cfg.Enabled = true
			if err := s.Configure(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			if !s.TryRecordUI(telemetry.NewSpanRecord("ui.render", "home", 12)) {
				t.Fatal("paint was not admitted")
			}
			var traces, metrics, logs atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/traces":
					if traces.Add(1) == 1 {
						w.WriteHeader(http.StatusServiceUnavailable)
					}
				case "/v1/metrics":
					metrics.Add(1)
					if revokeAfterMetric {
						if err := s.Configure(ctx, telemetry.DefaultConfig()); err != nil {
							t.Error(err)
						}
						if err := s.Configure(ctx, cfg); err != nil {
							t.Error(err)
						}
					}
					_, _ = w.Write([]byte(`{"partialSuccess":{"rejectedDataPoints":"1"}}`))
				case "/v1/logs":
					logs.Add(1)
					w.WriteHeader(http.StatusServiceUnavailable)
				default:
					t.Errorf("unexpected signal %s", r.URL.Path)
				}
			}))
			t.Cleanup(peer.Close)
			if accepted, err := s.exportBuffered(ctx, peer.URL); accepted != 1 || err != nil {
				t.Fatalf("retry trace: accepted %d, error %v", accepted, err)
			}
			if accepted, err := s.exportBuffered(ctx, peer.URL); accepted != 0 || err != nil {
				t.Fatalf("next export must have no replay: accepted %d, error %v", accepted, err)
			}
			wantLogs := int32(1)
			wantDropped := uint64(2)
			if revokeAfterMetric {
				wantLogs = 0
				wantDropped = 0
			}
			if status := s.Status(); status.Dropped != wantDropped {
				t.Fatalf("discarded unacknowledged page signals: got %d, want %d", status.Dropped, wantDropped)
			}
			if traces.Load() != 2 || metrics.Load() != 1 || logs.Load() != wantLogs {
				t.Fatalf("unexpected retry counts: traces=%d metrics=%d logs=%d (want logs=%d)", traces.Load(), metrics.Load(), logs.Load(), wantLogs)
			}
		})
	}
}

type pageSignalAttribute struct {
	Key   string
	Value struct {
		StringValue string
		DoubleValue float64
	}
}

func checkPagePaintMetrics(t *testing.T, raw []byte, fixture pagePaintFixture) {
	t.Helper()
	var payload struct {
		ResourceMetrics []struct {
			ScopeMetrics []struct {
				Metrics []struct {
					Name, Unit string
					Histogram  struct {
						AggregationTemporality int
						DataPoints             []struct {
							Count          string
							Sum            float64
							ExplicitBounds []float64
							BucketCounts   []string
							Attributes     []pageSignalAttribute
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.ResourceMetrics) != 1 || len(payload.ResourceMetrics[0].ScopeMetrics) != 1 {
		t.Fatalf("invalid metric groups: %s", raw)
	}
	metrics := payload.ResourceMetrics[0].ScopeMetrics[0].Metrics
	if len(metrics) != 1 || metrics[0].Name != "otto.ui.page.paint.duration" || metrics[0].Unit != "ms" {
		t.Fatalf("invalid page metric: %s", raw)
	}
	hist := metrics[0].Histogram
	if hist.AggregationTemporality != 1 || len(hist.DataPoints) != len(fixture.Samples) {
		t.Fatalf("want one histogram sample per route: %s", raw)
	}
	for i, point := range hist.DataPoints {
		want := fixture.Samples[i]
		if len(point.Attributes) != 1 || point.Attributes[0].Key != "otto.component" ||
			point.Attributes[0].Value.StringValue != want.Component || point.Count != "1" || point.Sum != want.DurationMS {
			t.Fatalf("%s: wrong metric point %+v", want.Route, point)
		}
		bounds := []float64{16, 50, 100, 250, 1000}
		counts := []string{"0", "0", "0", "0", "0", "0"}
		counts[sort.SearchFloat64s(bounds, want.DurationMS)] = "1"
		if !slices.Equal(point.ExplicitBounds, bounds) || !slices.Equal(point.BucketCounts, counts) {
			t.Fatalf("%s: wrong histogram buckets %+v", want.Route, point)
		}
	}
}

func checkPagePaintLogs(t *testing.T, raw []byte, fixture pagePaintFixture) {
	t.Helper()
	var payload struct {
		ResourceLogs []struct {
			ScopeLogs []struct {
				LogRecords []struct {
					Body           struct{ StringValue string }
					SeverityNumber int
					TraceID, SpanID string
					Attributes     []pageSignalAttribute
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.ResourceLogs) != 1 || len(payload.ResourceLogs[0].ScopeLogs) != 1 {
		t.Fatalf("invalid log groups: %s", raw)
	}
	records := payload.ResourceLogs[0].ScopeLogs[0].LogRecords
	if len(records) != len(fixture.Samples) {
		t.Fatalf("want one page log per route: %s", raw)
	}
	for i, record := range records {
		want := fixture.Samples[i]
		if record.Body.StringValue != "ui.page.paint" || record.SeverityNumber != 9 ||
			record.TraceID != "" || record.SpanID != "" || len(record.Attributes) != 2 ||
			record.Attributes[0].Key != "otto.component" || record.Attributes[0].Value.StringValue != want.Component ||
			record.Attributes[1].Key != "otto.duration_ms" || record.Attributes[1].Value.DoubleValue != want.DurationMS {
			t.Fatalf("%s: unexpected page log %+v", want.Route, record)
		}
	}
}
