package telemetrycollector

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"otto/internal/telemetry"
)

func TestRedisMeasuredWorkerHistogramAndFixedError(t *testing.T) {
	ctx := context.Background()
	s := coreService(t)
	cfg := s.Config()
	cfg.Enabled = true
	if err := s.Configure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	parent := telemetry.NewSpanRecord("http.post.connections..id..db.query", "database", 0)
	parent.Attributes["fixture"] = "private-redis-marker"
	scope := telemetry.Scope(ctx, s, parent)
	_, success := telemetry.BeginWorkerSpan(scope, "plugin.connectors.redis.query")
	_, failure := telemetry.BeginWorkerSpan(scope, "plugin.connectors.redis.query")
	success(20_000_000, "ok")
	failure(25_000_000, "error")

	lookalike := telemetry.NewSpanRecord("plugin.connectors.redis.query", "database", 5)
	lookalike.Kind, lookalike.ParentSpanID = "client", &parent.SpanID
	s.TryRecord(lookalike)
	var mu sync.Mutex
	var paths []string
	var metrics, logs []byte
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v1/metrics":
			metrics = body
		case "/v1/logs":
			logs = body
		}
	}))
	t.Cleanup(peer.Close)
	if accepted, err := s.exportBuffered(ctx, peer.URL); err != nil || accepted != 3 {
		t.Fatalf("expected three allowed traces: %d %v", accepted, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(paths, []string{"/v1/traces", "/v1/logs", "/v1/metrics"}) {
		t.Fatalf("unexpected signal batches: %v", paths)
	}
	var data struct {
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
	if e := json.Unmarshal(metrics, &data); e != nil {
		t.Fatal(e)
	}
	if len(data.ResourceMetrics) != 1 || len(data.ResourceMetrics[0].ScopeMetrics) != 1 {
		t.Fatal("wrong raw scope cardinality")
	}
	scopeMetrics := data.ResourceMetrics[0].ScopeMetrics[0]
	if scopeMetrics.Scope.Name != "otto.connectors" || len(scopeMetrics.Metrics) != 1 {
		t.Fatal("missing Redis instrument")
	}
	metric := scopeMetrics.Metrics[0]
	if metric.Name != "otto.connectors.redis.query.duration" || metric.Unit != "ms" ||
		metric.Histogram.AggregationTemporality != 1 || len(metric.Histogram.DataPoints) != 2 {
		t.Fatal("invalid Redis delta histogram")
	}
	for i, point := range metric.Histogram.DataPoints {
		if point.Count != "1" || point.Sum != []float64{20, 25}[i] || len(point.Attributes) != 2 ||
			point.Attributes[0].Key != "otto.component" || point.Attributes[0].Value.StringValue != "database" ||
			point.Attributes[1].Key != "otto.status" || point.Attributes[1].Value.StringValue != []string{"ok", "error"}[i] {
			t.Fatal("the non-measured trace changed the raw signal or labels")
		}
	}
	if strings.Contains(string(metrics), parent.TraceID) || strings.Contains(string(metrics), parent.SpanID) ||
		strings.Contains(string(metrics), "private-redis-marker") || strings.Contains(string(logs), "private-redis-marker") ||
		strings.Count(string(logs), "operation.error") != 1 {
		t.Fatal("metrics or fixed error log exposed unexpected data")
	}
}
