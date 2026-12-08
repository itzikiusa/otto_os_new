package telemetrycollector

import (
	"context"
	"errors"
	"os"
	"otto/internal/telemetry"
	"otto/internal/usage"
	"path/filepath"
	"testing"
	"time"
)

func coreService(t *testing.T) *Service {
	t.Helper()
	engine := usage.StartEngine(context.Background(), usage.Config{Enabled: false}, filepath.Join(t.TempDir(), "usage"), usage.EngineOptions{})
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := New(engine, t.TempDir(), telemetry.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return s
}
func TestSourceConsentDisableClearsBoundedQueueWithoutStartingCollector(t *testing.T) {
	s := coreService(t)
	dir := s.dir
	if s.TryRecord(telemetry.NewSpanRecord("http.server", "server", 12)) {
		t.Fatal("consent disabled")
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	c := s.Config()
	c.Enabled = true
	if err := s.Configure(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	for range queueLimit {
		if !s.TryRecord(telemetry.NewSpanRecord("http.server", "server", 12)) {
			t.Fatal("queue premature refusal")
		}
	}
	if s.TryRecord(telemetry.NewSpanRecord("http.server", "server", 12)) {
		t.Fatal("queue unbounded")
	}
	if s.Status().Dropped != 1 {
		t.Fatal(s.Status())
	}
	if err := s.Configure(context.Background(), telemetry.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if s.Status().Queued != 0 {
		t.Fatal(s.Status())
	}
	if s.Status().CollectorReady {
		t.Fatal("fake collector ready")
	}
}
func TestConsentRevisionFencesStaleSamplesAndCloseFencesAdmission(t *testing.T) {
	s := coreService(t)
	c := s.Config()
	c.Enabled = true
	if err := s.Configure(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	revision := s.Revision()
	if err := s.Configure(context.Background(), telemetry.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if err := s.Configure(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	cpu := 5.0
	if s.publishPoint(revision, telemetry.ResourcePoint{Timestamp: 120, Process: "daemon", CPUPercent: &cpu}) {
		t.Fatal("revoked sample published after reenable")
	}
	if !s.publishPoint(s.Revision(), telemetry.ResourcePoint{Timestamp: 120, Process: "daemon", CPUPercent: &cpu}) {
		t.Fatal("current sample rejected")
	}
	if s.Status().BufferedSamples != 1 {
		t.Fatal(s.Status())
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.Enabled() || s.TryRecord(telemetry.NewSpanRecord("http.server", "server", 1)) {
		t.Fatal("closed admission")
	}
	if err := s.Configure(context.Background(), c); err == nil {
		t.Fatal("closed configure")
	}
}
func TestCloseReportsUnjoinedTransportAndCanBeRetried(t *testing.T) {
	s := coreService(t)
	release, entered := make(chan struct{}), make(chan struct{})
	if !s.beginJob() {
		t.Fatal("not admitted")
	}
	go func() { defer s.endJob(); close(entered); <-release }()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := s.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if s.beginJob() {
		t.Fatal("late admission")
	}
	close(release)
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestPendingLogsStayBoundedAndOwnTheirBodies(t *testing.T) {
	s := coreService(t)
	body := map[string]any{"resourceLogs": []any{map[string]any{"marker": "original"}}}
	for range logLimit + 1 {
		s.pushLog(body)
	}
	body["resourceLogs"] = nil
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.logs) != logLimit || s.dropped != 1 {
		t.Fatal(len(s.logs), s.dropped)
	}
	if s.logs[0].(map[string]any)["resourceLogs"] == nil {
		t.Fatal("caller mutation leaked into queue")
	}
}
