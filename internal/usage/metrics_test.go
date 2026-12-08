package usage

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMetricsParkedBufferAndForegroundWakeFlush(t *testing.T) {
	ctx := context.Background()
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT INTO system_metrics") {
			b, _ := io.ReadAll(r.Body)
			count.Add(int32(len(strings.Split(strings.TrimSpace(string(b)), "\n"))))
		}
	}))
	defer server.Close()
	s := &fixtureStarter{url: server.URL}
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	e := StartEngine(ctx, DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "fixture", nil }, ClickHouse: ClickHouseOptions{Starter: s}, Now: func() time.Time { return now }})
	defer e.Close()
	ready, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := e.WaitReady(ready); err != nil {
		t.Fatal(err)
	}
	if wanted := e.SamplerWanted(0); wanted {
		t.Fatal("idle sampler runs")
	}
	if !e.SamplerWanted(1) {
		t.Fatal("active sampler off")
	}
	if err := e.StoreMetric(ctx, Metric{CPUPct: 0, ActiveSessions: 2}); err != nil {
		t.Fatal(err)
	}
	liveRows, err := e.Metrics(ctx, 60)
	if err != nil || len(liveRows) != 1 || !e.SamplerWanted(0) {
		t.Fatal(liveRows, err)
	}
	waitMaintenanceFixture(t, e)
	if ok, err := e.ClickHouse().MaybePark(ctx, 0); !ok || err != nil {
		t.Fatal(ok, err)
	}
	for i := 1; i < 3; i++ {
		if err := e.StoreMetric(ctx, Metric{CPUPct: float64(i), ActiveSessions: 2}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := e.FlushMetrics(ctx); n != 0 || err != nil || count.Load() != 0 || !e.ClickHouse().Parked() {
		t.Fatal(n, err, count.Load())
	}
	if _, err := e.QueryRows(ctx, "SELECT private_wake"); err != nil {
		t.Fatal(err)
	} // a foreground read wakes the actual transport and the wake flusher delivers held metrics
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatal("wake did not flush metrics")
		case <-ticker.C:
			if count.Load() == 3 {
				return
			}
		}
	}
}
func TestFailedMetricsRequeueOldBeforeConcurrentNewBounded(t *testing.T) {
	ctx := context.Background()
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var fail atomic.Bool
	fail.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT INTO system_metrics") {
			once.Do(func() { close(started); <-release })
			if fail.Load() {
				w.WriteHeader(500)
			}
		}
	}))
	defer server.Close()
	s := &fixtureStarter{url: server.URL}
	e := StartEngine(ctx, DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "fixture", nil }, ClickHouse: ClickHouseOptions{Starter: s}})
	defer e.Close()
	ready, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := e.WaitReady(ready); err != nil {
		t.Fatal(err)
	}
	e.StoreMetric(ctx, Metric{CPUPct: 1})
	done := make(chan error, 1)
	go func() { _, err := e.FlushMetrics(ctx); done <- err }()
	<-started
	e.StoreMetric(ctx, Metric{CPUPct: 2})
	close(release)
	if err := <-done; err == nil {
		t.Fatal("failure hidden")
	}
	e.metrics.mu.Lock()
	if len(e.metrics.rows) != 2 || e.metrics.rows[0].metric.CPUPct != 1 || e.metrics.rows[1].metric.CPUPct != 2 {
		t.Fatal(e.metrics.rows)
	}
	e.metrics.mu.Unlock()
	for i := 0; i < 2001; i++ {
		e.StoreMetric(ctx, Metric{CPUPct: float64(i)})
	}
	e.metrics.mu.Lock()
	if len(e.metrics.rows) != 2000 || e.metrics.rows[0].metric.CPUPct != 1 || e.metrics.rows[1999].metric.CPUPct != 2000 {
		t.Fatal("metrics bound/order")
	}
	e.metrics.mu.Unlock()
	fail.Store(false)
}

func TestMetricsFullU32MinuteWindowDoesNotOverflowDuration(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	s := &fixtureStarter{url: server.URL}
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	e := StartEngine(ctx, DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "fixture", nil }, ClickHouse: ClickHouseOptions{Starter: s}, Now: func() time.Time { return now }})
	defer e.Close()
	ready, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := e.WaitReady(ready); err != nil {
		t.Fatal(err)
	}
	if err := e.StoreMetric(ctx, Metric{CPUPct: 7}); err != nil {
		t.Fatal(err)
	}
	rows, err := e.Metrics(ctx, ^uint32(0))
	if err != nil || len(rows) != 1 || rows[0].CPUPct != 7 {
		t.Fatal("u32 minutes overflowed into future cutoff", rows, err)
	}
}

func TestMetricPointSerdeNonfiniteAndFloatWireKinds(t *testing.T) {
	b, err := json.Marshal(MetricPoint{TS: "private", Metric: Metric{CPUPct: math.NaN(), MemUsedMB: 1e-6}})
	if err != nil || !strings.Contains(string(b), `"ts":"private"`) || !strings.Contains(string(b), `"cpu_pct":null`) || !strings.Contains(string(b), `"mem_used_mb":1e-6`) {
		t.Fatal(string(b), err)
	}
}
