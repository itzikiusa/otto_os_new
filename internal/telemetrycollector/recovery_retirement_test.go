package telemetrycollector

import (
	"context"
	"net/http"
	"otto/internal/telemetry"
	"testing"
	"time"
)

// A source25 captured Close can occur after accepted rows reach ClickHouse but
// while the prior managed flush is still draining. Retirement fencing must
// request the actual Engine heal now, not defer discovery to a retry60s later.
func TestRetiredCaptureStartsRecoveryBeforeExportRetry(t *testing.T) {
	engine, starter := privateUsageEngine(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), nil)
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = true
	s, err := New(engine, t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	captured := engine.ClickHouse()
	if err = captured.Close(); err != nil {
		t.Fatal(err)
	}
	if s.capturedCurrent(captured, s.Revision()) {
		t.Fatal("retired capture accepted")
	}
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatal("retirement detected but recovery deferred until export retry", starter.starts.Load())
		case <-tick.C:
			if current := engine.ClickHouse(); current != nil && current != captured && current.ServerAlive() {
				if starter.starts.Load() != 2 {
					t.Fatal("recovery did not create exactly one replacement", starter.starts.Load())
				}
				return
			}
		}
	}
}
func TestRetiredOldCaptureDoesNotRestartHealthyReplacement(t *testing.T) {
	engine, starter := privateUsageEngine(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), nil)
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = true
	s, err := New(engine, t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	old := engine.ClickHouse()
	if err = engine.Reinit(context.Background(), engine.Config()); err != nil {
		t.Fatal(err)
	}
	current := engine.ClickHouse()
	if s.capturedCurrent(old, s.Revision()) {
		t.Fatal("old capture accepted")
	}
	time.Sleep(20 * time.Millisecond)
	if engine.ClickHouse() != current || starter.starts.Load() != 2 {
		t.Fatal("old retired object restarted healthy replacement")
	}
}
