package telemetrycollector

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/telemetry"
	"otto/internal/usage"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type ownedPeerProcess struct{ stopped atomic.Bool }

func (p *ownedPeerProcess) PID() int                   { return 987654 }
func (p *ownedPeerProcess) Alive() bool                { return !p.stopped.Load() }
func (p *ownedPeerProcess) Stop(context.Context) error { p.stopped.Store(true); return nil }

type ownedPeerStarter struct {
	endpoint string
	starts   atomic.Int32
}

func (p *ownedPeerStarter) Start(context.Context, string, string) (usage.Process, string, error) {
	p.starts.Add(1)
	return &ownedPeerProcess{}, p.endpoint, nil
}
func privateUsageEngine(t *testing.T, handler http.Handler, now func() time.Time) (*usage.Engine, *ownedPeerStarter) {
	t.Helper()
	peer := httptest.NewServer(handler)
	t.Cleanup(peer.Close)
	starter := &ownedPeerStarter{endpoint: peer.URL}
	dir := t.TempDir()
	// Keep this schema/lease fixture independent of usage's separately tested
	// one-time compaction worker and its foreground lease/clock effects.
	if err := os.MkdirAll(filepath.Join(dir, "clickhouse"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "clickhouse", ".usage_compacted_v2"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	e := usage.StartEngine(context.Background(), usage.DefaultConfig(), dir, usage.EngineOptions{Locate: func(*string) (string, error) { return "private-usage-peer", nil }, ClickHouse: usage.ClickHouseOptions{Starter: starter, Now: now}, IdleCheck: time.Hour})
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	return e, starter
}
func TestCapturedSchemaUsesForegroundStampAndRejectsReplacement(t *testing.T) {
	var ticks atomic.Int64
	ticks.Store(100)
	var mu sync.Mutex
	telemetrySQL := []string{}
	e, _ := privateUsageEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "otto_telemetry.") {
			mu.Lock()
			telemetrySQL = append(telemetrySQL, string(raw))
			mu.Unlock()
		}
	}), func() time.Time { return time.Unix(ticks.Load(), 0) })
	s, err := New(e, t.TempDir(), telemetry.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	cfg := s.Config()
	cfg.Enabled = true
	s.Configure(context.Background(), cfg)
	c := e.ClickHouse()
	lease := c.TryKeepAwakeBackground()
	if lease == nil {
		t.Fatal("no actual lease")
	}
	ticks.Store(200)
	if err = s.ensureCapturedSchema(context.Background(), c, s.Revision(), cfg); err != nil {
		t.Fatal(err)
	}
	lease.Close()
	ticks.Store(201)
	if parked, err := c.MaybePark(context.Background(), 10*time.Second); parked || err != nil {
		t.Fatal("captured schema failed to stamp idle", parked, err)
	}
	if err = e.Reinit(context.Background(), e.Config()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	before := len(telemetrySQL)
	mu.Unlock()
	if err = s.ensureCapturedSchema(context.Background(), c, s.Revision(), cfg); err == nil {
		t.Fatal("retired capture accepted")
	}
	mu.Lock()
	after := len(telemetrySQL)
	mu.Unlock()
	if before != after {
		t.Fatal("schema switched to replacement", before, after)
	}
}
func TestNonurgentFlushLeavesParkedEngineAndRequestUnchanged(t *testing.T) {
	var ticks atomic.Int64
	ticks.Store(100)
	e, starter := privateUsageEngine(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), func() time.Time { return time.Unix(ticks.Load(), 0) })
	s, err := New(e, t.TempDir(), telemetry.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	cfg := s.Config()
	cfg.Enabled = true
	s.Configure(context.Background(), cfg)
	ticks.Store(200)
	if parked, err := e.ClickHouse().MaybePark(context.Background(), time.Second); !parked || err != nil {
		t.Fatal(parked, err)
	}
	s.RequestFlush()
	if err = s.flush(context.Background(), cfg, false); err != nil {
		t.Fatal(err)
	}
	if starter.starts.Load() != 1 || !e.ClickHouse().Parked() || !s.flushRequested || s.Status().LastFlushAt != nil {
		t.Fatal("nonurgent flush woke/consumed request", starter.starts.Load(), s.Status())
	}
}
func TestScheduledAnalysisFailureDoesNotBackoffCollectorStartup(t *testing.T) {
	s := coreService(t)
	cfg := s.Config()
	cfg.Enabled = true
	s.Configure(context.Background(), cfg)
	last := int64(1)
	s.mu.Lock()
	s.persisted.ScheduleStartedAt = &last
	s.mu.Unlock()
	if err := s.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nextStart != nil || s.analysisRetry == nil || s.lastError == nil || *s.lastError != "Scheduled telemetry analysis failed; retrying later." {
		t.Fatal(s.nextStart, s.analysisRetry, s.lastError)
	}
}

func TestAnalysisUsesActualForegroundQueriesAndPersistsDismissal(t *testing.T) {
	var seen atomic.Int32
	e, _ := privateUsageEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sql := string(raw)
		switch {
		case strings.Contains(sql, "HAVING count >="):
			seen.Add(1)
			io.WriteString(w, `{"component":"server","name":"slow","count":"4","errors":0,"p50_ms":100,"p95_ms":200,"max_ms":300,"total_ms":800,"trace_id":"abc"}`+"\n")
		case strings.Contains(sql, "child) child"):
			w.WriteHeader(500)
		case strings.Contains(sql, "SELECT p.SpanAttributes"):
			io.WriteString(w, `{"component":"server","name":"slow","self_ms":700}`+"\n")
		case strings.Contains(sql, "SELECT process,countMerge(calls)"):
			seen.Add(1)
			io.WriteString(w, `{"process":"daemon","count":2,"cpu":120,"rss":300}`+"\n")
		}
	}), nil)
	s, err := New(e, t.TempDir(), telemetry.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	cfg := s.Config()
	cfg.Enabled = true
	s.Configure(context.Background(), cfg)
	list, err := s.Analyze(context.Background())
	if err != nil || len(list) != 2 || seen.Load() != 2 {
		t.Fatal(list, err, seen.Load())
	}
	if list[0].Name != "slow" || list[0].Count != 4 || list[0].SelfMS == nil || *list[0].SelfMS != 700 || list[1].Kind != "resource" {
		t.Fatal(list)
	}
	if err = s.Dismiss(context.Background(), list[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(s.Suggestions()) != 1 {
		t.Fatal(s.Suggestions())
	}
	list, err = s.Analyze(context.Background())
	if err != nil || len(list) != 1 || list[0].Kind != "resource" {
		t.Fatal(list, err)
	}
	persisted := loadPersisted(s.dir)
	if len(persisted.DismissedIDs) != 1 || len(persisted.Suggestions) != 2 || persisted.LastAnalysisAt == nil {
		t.Fatal(persisted)
	}
	if err = s.Dismiss(context.Background(), "missing"); err == nil || err.Error() != "recommendation not found" {
		t.Fatal(err)
	}
}

func TestCloseCancelsAndJoinsActualAnalysisRequest(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e, _ := privateUsageEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "HAVING count >=") {
			once.Do(func() { close(entered) })
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}
	}), nil)
	defer close(release)
	s, err := New(e, t.TempDir(), telemetry.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	cfg := s.Config()
	cfg.Enabled = true
	s.Configure(context.Background(), cfg)
	done := make(chan error, 1)
	go func() { _, err := s.Analyze(context.Background()); done <- err }()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err = s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err == nil {
		t.Fatal("closed owned request reported success")
	}
	if s.Status().LastAnalysisAt != nil {
		t.Fatal("late canceled analysis published")
	}
}
func TestOverviewClampsAndFoldsActualHistoricalRows(t *testing.T) {
	var operationsQuery, resourcesQuery string
	var mu sync.Mutex
	e, _ := privateUsageEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sql := string(raw)
		switch {
		case strings.Contains(sql, "SELECT count() n FROM system.tables"):
			io.WriteString(w, `{"n":1}`+"\n")
		case strings.Contains(sql, "countMerge(calls) count,sumMerge"):
			mu.Lock()
			operationsQuery = sql
			mu.Unlock()
			io.WriteString(w, `{"name":"kept","count":1}`+"\n")
		case strings.Contains(sql, "toUnixTimestamp(toStartOfInterval"):
			mu.Lock()
			resourcesQuery = sql
			mu.Unlock()
			io.WriteString(w, `{"timestamp":120,"process":"daemon","metric":"otto.process.rss","value":"64"}`+"\n"+`{"timestamp":60,"process":"usage","metric":"otto.process.cpu","value":7}`+"\n"+`{"timestamp":120,"process":"daemon","metric":"otto.process.cpu","value":3}`+"\n")
		}
	}), nil)
	s, err := New(e, t.TempDir(), telemetry.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	result, err := s.Overview(context.Background(), 999)
	if err != nil {
		t.Fatal(err)
	}
	if result.Hours != 168 || len(result.Operations) != 1 || result.Operations[0].Name != "kept" || len(result.Resources) != 2 {
		t.Fatal(result)
	}
	if result.Resources[0].Timestamp != 60 || result.Resources[1].CPUPercent == nil || *result.Resources[1].CPUPercent != 3 || result.Resources[1].RSSMB == nil || *result.Resources[1].RSSMB != 64 {
		t.Fatal(result.Resources)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(operationsQuery, "INTERVAL 24 HOUR") || !strings.Contains(resourcesQuery, "INTERVAL 168 HOUR") {
		t.Fatal(operationsQuery, resourcesQuery)
	}
	if s.flushRequested {
		t.Fatal("disabled historical read requested flush")
	}
}
