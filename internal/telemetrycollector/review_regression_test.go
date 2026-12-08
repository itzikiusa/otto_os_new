package telemetrycollector

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/telemetry"
)

func TestReviewPersistedTypedSerdeUnknownAndSequenceForms(t *testing.T) {
	// Source lib.rs Persisted derives Deserialize and load uses from_slice::<Persisted>,
	// not a preliminary serde_json::Value. Unknown fields use IgnoredAny; a
	// derived struct also accepts its field-order sequence representation.
	for _, raw := range []string{
		`{"suggestions":[],"last_analysis_at":17,"unknown":1e400}`,
		`{"suggestions":[],"last_analysis_at":17,"unknown":"\ud800"}`,
		`[null,null,[],17,[]]`,
	} {
		t.Run(raw, func(t *testing.T) {
			got := decodePersisted([]byte(raw))
			if got.LastAnalysisAt == nil || *got.LastAnalysisAt != 17 {
				t.Fatalf("source-accepted persisted state was reset to defaults: %+v", got)
			}
		})
	}
}

func TestReviewRetainedFlushSuccessfulJoinReleasesActualUsageLease(t *testing.T) {
	var ticks atomic.Int64
	ticks.Store(100)
	engine, _ := privateUsageEngine(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), func() time.Time { return time.Unix(ticks.Load(), 0) })
	s, err := New(engine, t.TempDir(), telemetry.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	usageCH := engine.ClickHouse()
	lease := usageCH.TryKeepAwakeBackground()
	if lease == nil {
		t.Fatal("actual usage background lease unavailable")
	}
	defer lease.Close()
	runtime := newManagedRuntime(&policyReader{})
	s.managed = runtime
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireOwnerLock(filepath.Clean(s.dir))
	if err != nil {
		t.Fatal(err)
	}
	// This is an injected already-exited child with an unfinished join, not a
	// native process. Actual Collector.Stop, runtime ownership/lock cleanup and
	// the real usage Lease bookkeeping execute; no command/signal/wait runs.
	collector := &Collector{runtime: runtime, exited: true, waitDone: make(chan struct{}), stopDone: make(chan struct{}), lock: lock}
	runtime.collectors[collector] = struct{}{}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	stopErr := collector.Stop(cancelled)
	if !errors.Is(stopErr, context.Canceled) {
		close(collector.waitDone)
		t.Fatal(stopErr)
	}
	s.retainFlush(collector, lease, stopErr)
	close(collector.waitDone)
	bounded, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	if err := s.Close(bounded); err != nil {
		t.Errorf("successful cleanup retained historical Stop error: %v", err)
	}
	if err := s.Close(bounded); err != nil {
		t.Errorf("Close retry cannot observe successful cleanup: %v", err)
	}
	verified, err := acquireOwnerLock(s.dir)
	if err != nil {
		t.Fatal("collector cleanup did not release actual owner lock", err)
	}
	verified.Close()
	ticks.Store(1000)
	if parked, err := usageCH.MaybePark(context.Background(), 10*time.Second); err != nil || !parked {
		t.Errorf("joined collector still retains actual usage lease: parked=%v err=%v", parked, err)
	}
}
