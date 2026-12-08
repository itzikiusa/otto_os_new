package telemetrycollector

import (
	"context"
	"errors"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/telemetry"
)

func TestReviewJoinedCollectorIOErrorDoesNotPinActualUsageLease(t *testing.T) {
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
	lock, err := acquireOwnerLock(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.CreateTemp(s.dir, "private-already-closed-log-")
	if err != nil {
		lock.Close()
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		lock.Close()
		t.Fatal(err)
	}
	// An injected already-exited child avoids native process execution. The
	// actual Stop joins, observes the real file-close error, releases the real
	// ownership lock and unregisters itself. Historical I/O failure must remain
	// visible without pretending a fully joined process still owns a lease.
	collector := &Collector{runtime: runtime, exited: true, waitDone: make(chan struct{}), stopDone: make(chan struct{}), lock: lock, log: log}
	close(collector.waitDone)
	runtime.collectors[collector] = struct{}{}
	bounded, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	stopErr := collector.Stop(bounded)
	if !errors.Is(stopErr, os.ErrClosed) {
		t.Fatal("expected actual already-closed log error", stopErr)
	}
	verified, err := acquireOwnerLock(s.dir)
	if err != nil {
		t.Fatal("joined collector still owns private lock", err)
	}
	verified.Close()
	s.retainFlush(collector, lease, stopErr)
	if err := s.Close(bounded); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Close suppressed historical I/O error: %v", err)
	}
	ticks.Store(1000)
	if parked, err := usageCH.MaybePark(context.Background(), 10*time.Second); err != nil || !parked {
		t.Errorf("confirmed joined collector's historical I/O error pins usage lease: parked=%v err=%v", parked, err)
	}
}
