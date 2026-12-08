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

func TestRetainedCleanupTimeoutPinsLeaseUntilActualJoinThenReleases(t *testing.T) {
	var ticks atomic.Int64
	ticks.Store(100)
	e, _ := privateUsageEngine(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), func() time.Time { return time.Unix(ticks.Load(), 0) })
	s, err := New(e, t.TempDir(), telemetry.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	lease := e.ClickHouse().TryKeepAwakeBackground()
	if lease == nil {
		t.Fatal("no actual lease")
	}
	defer lease.Close()
	runtime := newManagedRuntime(&policyReader{})
	s.managed = runtime
	if err = os.MkdirAll(s.dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireOwnerLock(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	collector := &Collector{runtime: runtime, exited: true, waitDone: make(chan struct{}), stopDone: make(chan struct{}), lock: lock}
	runtime.collectors[collector] = struct{}{}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	stopErr := collector.Stop(canceled)
	if !errors.Is(stopErr, context.Canceled) {
		close(collector.waitDone)
		t.Fatal(stopErr)
	}
	s.retainFlush(collector, lease, stopErr)
	short, done := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer done()
	if err = s.Close(short); !errors.Is(err, context.DeadlineExceeded) {
		close(collector.waitDone)
		t.Fatal("unjoined close reported success", err)
	}
	if s.ShutdownComplete() {
		close(collector.waitDone)
		t.Fatal("unjoined shutdown receipt")
	}
	ticks.Store(1000)
	if parked, err := e.ClickHouse().MaybePark(context.Background(), time.Second); parked || err != nil {
		close(collector.waitDone)
		t.Fatal("lease released before cleanup", parked, err)
	}
	if got, err := acquireOwnerLock(s.dir); err == nil {
		got.Close()
		close(collector.waitDone)
		t.Fatal("owner lock released before cleanup")
	}
	close(collector.waitDone)
	bounded, finish := context.WithTimeout(context.Background(), time.Second)
	defer finish()
	if err = s.Close(bounded); err != nil {
		t.Fatal(err)
	}
	if !s.ShutdownComplete() {
		t.Fatal("joined shutdown receipt absent")
	}
	if len(s.retained) != 0 {
		t.Fatal("retained owner not removed", len(s.retained))
	}
	if parked, err := e.ClickHouse().MaybePark(context.Background(), time.Second); !parked || err != nil {
		t.Fatal("lease not released after actual join", parked, err)
	}
}

func TestJoinedCleanupDiagnosticIsReportedOnceAndReceiptAllowsTeardown(t *testing.T) {
	base := coreService(t)
	runtime := newManagedRuntime(&policyReader{})
	base.managed = runtime
	if base.ShutdownComplete() {
		t.Fatal("unstarted shutdown claimed complete")
	}
	if err := os.MkdirAll(base.dir, 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.CreateTemp(base.dir, "owned-log-")
	if err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	collector := &Collector{runtime: runtime, exited: true, waitDone: make(chan struct{}), stopDone: make(chan struct{}), log: file}
	close(collector.waitDone)
	runtime.collectors[collector] = struct{}{}
	if err = base.Close(context.Background()); !errors.Is(err, os.ErrClosed) {
		t.Fatal("historical diagnostic suppressed", err)
	}
	if !base.ShutdownComplete() {
		t.Fatal("joined diagnostic treated as live ownership")
	}
	if err = base.Close(context.Background()); err != nil {
		t.Fatal("joined diagnostic repeated forever", err)
	}
	status := base.Status()
	if status.LastError == nil || *status.LastError != "Local telemetry collector cleanup completed with an error; see telemetry/collector.log." {
		t.Fatal("safe diagnostic missing", status)
	}
}
