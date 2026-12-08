package tailer

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/usage/model"
	"otto/internal/usage/reportmodel"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type clockControlSink struct {
	loads     atomic.Int32
	delivered atomic.Int32
	output    atomic.Uint64
	failLoads int32
	block     atomic.Bool
	entered   chan error
	release   chan struct{}
}

func (s *clockControlSink) IngestionCheckpoint(context.Context) (json.RawMessage, error) {
	if s.loads.Add(1) <= s.failLoads {
		return nil, errors.New("owned checkpoint fault")
	}
	return nil, nil
}
func (s *clockControlSink) CommitIngestion(ctx context.Context, _ json.RawMessage, events []model.Event) error {
	if s.block.Load() {
		s.entered <- ctx.Err()
		<-s.release
	}
	for _, event := range events {
		s.delivered.Add(1)
		s.output.Add(event.OutputTokens)
	}
	return nil
}
func (s *clockControlSink) SetTailerStatus(reportmodel.TailerStatus) {}

type clockControlWatch struct{ closed chan struct{} }

func (w *clockControlWatch) EnsureRoots([]string) {}
func (w *clockControlWatch) Close() error         { close(w.closed); return nil }

func TestUsageClockPreservesExactRetryBudgetsAndClose(t *testing.T) {
	clock := newUsageClock()
	sink := &clockControlSink{failLoads: 2}
	watch := &clockControlWatch{closed: make(chan struct{})}
	tr := New(Options{Clock: clock, Sink: sink, Sessions: &attributionRows{}, Home: t.TempDir(), DataDir: t.TempDir(), WatchFactory: func(func(WatchBatch)) (WatchStream, error) { return watch, nil }})
	handle := tr.Start(context.Background())
	t.Cleanup(func() { _ = handle.Close() })
	for attempt, duration := range []time.Duration{5 * time.Second, 10 * time.Second} {
		clock.next(t, duration)
		if got := sink.loads.Load(); got != int32(attempt+1) {
			t.Fatal("retry attempt count", got)
		}
		clock.advance(duration - time.Nanosecond)
		if got := sink.loads.Load(); got != int32(attempt+1) {
			t.Fatal("retry happened before original budget", got)
		}
		clock.advance(time.Nanosecond)
	}
	clock.next(t, ScanInterval)
	if sink.loads.Load() != 3 {
		t.Fatal("recovered initialization did not complete")
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("close left scan timer armed")
	}
	select {
	case <-watch.closed:
	default:
		t.Fatal("close did not join watcher")
	}
}

func TestUsageClockCloseDuringDebounceJoinsUncancelledFinalFlush(t *testing.T) {
	clock := newUsageClock()
	sink := &clockControlSink{entered: make(chan error, 1), release: make(chan struct{})}
	watch := &clockControlWatch{closed: make(chan struct{})}
	ready := make(chan func(WatchBatch), 1)
	home := t.TempDir()
	path := filepath.Join(home, ".claude/projects/-private/final-flush.jsonl")
	writeTranscript(t, path, "")
	tr := New(Options{Clock: clock, Sink: sink, Sessions: &attributionRows{}, Home: home, DataDir: t.TempDir(), WatchFactory: func(callback func(WatchBatch)) (WatchStream, error) { ready <- callback; return watch, nil }})
	handle := tr.Start(context.Background())
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(sink.release) }); _ = handle.Close() })
	var callback func(WatchBatch)
	select {
	case callback = <-ready:
	case <-time.After(8 * time.Second):
		t.Fatal("watcher not registered")
	}
	clock.next(t, ScanInterval)
	writeTranscript(t, path, assistantRecord("final-flush", 7, false))
	callback(WatchBatch{Paths: []string{path}})
	clock.next(t, FSDebounce)
	clock.advance(FSDebounce)
	clock.next(t, ScanInterval)
	if sink.delivered.Load() != 0 {
		t.Fatal("incomplete accepted response published before final flush")
	}
	sink.block.Store(true)
	callback(WatchBatch{Rescan: true})
	clock.next(t, FSDebounce)
	finished := make(chan error, 1)
	go func() { finished <- handle.Close() }()
	select {
	case err := <-sink.entered:
		if err != nil {
			t.Fatal("final flush inherited cancelled context", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("final journal flush not reached")
	}
	select {
	case err := <-finished:
		t.Fatal("close returned before accepted final flush", err)
	default:
	}
	if clock.activeCount() != 0 {
		t.Fatal("close left debounce timer armed")
	}
	release.Do(func() { close(sink.release) })
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("close did not join final flush")
	}
	select {
	case <-watch.closed:
	default:
		t.Fatal("close did not join watcher after final flush")
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	if sink.delivered.Load() != 1 || sink.output.Load() != 7 {
		t.Fatal("accepted response lost or duplicated at final flush", sink.delivered.Load(), sink.output.Load())
	}
}

func TestUsageDefaultClockAndPolicyBudgetsRemainReal(t *testing.T) {
	tr, _, _, _ := driverFixture(t)
	if FSDebounce != 2*time.Second || ScanInterval != 20*time.Second || ReconcileInterval != 600*time.Second {
		t.Fatal("source periods changed")
	}
	before := time.Now()
	now := tr.now()
	after := time.Now()
	if now.Before(before) || now.After(after) {
		t.Fatal("default Now is not wall clock")
	}
	timer := tr.clock.NewTimer(0)
	defer timer.Stop()
	select {
	case <-timer.C():
	case <-time.After(8 * time.Second):
		t.Fatal("default timer is not native")
	}
}

func TestUsageClockCloseCancelsRegisteredRetryWithoutAdvancingTime(t *testing.T) {
	clock := newUsageClock()
	sink := &clockControlSink{failLoads: 10}
	tr := New(Options{Clock: clock, Sink: sink, Sessions: &attributionRows{}, Home: t.TempDir(), DataDir: t.TempDir()})
	handle := tr.Start(context.Background())
	t.Cleanup(func() { _ = handle.Close() })
	clock.next(t, 5*time.Second)
	before := clock.Now()
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	if !clock.Now().Equal(before) || clock.activeCount() != 0 || sink.loads.Load() != 1 {
		t.Fatal("cancellation advanced time or retried initialization")
	}
}
