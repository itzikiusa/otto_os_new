package product

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/orchestrator"
	"otto/internal/sessionmanager"
)

type stepWatchClock struct {
	now    time.Time
	sleeps chan time.Duration
	ticks  chan struct{}
}

func (c *stepWatchClock) Now() time.Time { return c.now }
func (c *stepWatchClock) Sleep(ctx context.Context, d time.Duration) error {
	select {
	case c.sleeps <- d:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-c.ticks:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func privateWatcherFixture(t *testing.T) (*Watcher, WatcherOptions) {
	t.Helper()
	o, r := runtimeFixture(t)
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: "never-execute-watcher-private", Home: r.options.Home, ScratchRoot: filepath.Join(t.TempDir(), "uncreated"), Lifecycle: context.Background()})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close() // every attempted turn must use this genuine closed owner.
	orch := orchestrator.NewOrchestrator(runner)
	producer, e := improve.NewRealProposalProducer(orch)
	if e != nil {
		t.Fatal(e)
	}
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: o.Store, Events: o.Events, Home: r.options.Home, LibraryRoot: t.TempDir(), Producer: producer})
	if e != nil {
		t.Fatal(e)
	}
	engine, e := improve.NewEngine(context.Background(), improve.EngineOptions{Feedback: feedback})
	if e != nil {
		t.Fatal(e)
	}
	if e = engine.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	opts := WatcherOptions{Store: o.Store, Repository: o.Repository, Product: r.options.Service, Orchestrator: orch, Improve: engine, Events: o.Events, Trust: sessionmanager.NewTrustStore(r.options.Home), DefaultProvider: "codex"}
	w, e := NewWatcher(opts)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := w.Close(context.Background()); e != nil {
			t.Error(e)
		}
		engine.Close(context.Background())
		runner.Close()
	})
	return w, opts
}
func TestWatcherConstructorIsInertAndChecksActualOwnerIdentity(t *testing.T) {
	w, o := privateWatcherFixture(t)
	_, root := o.Orchestrator.UntrustedTrustTarget()
	if _, e := os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("constructor allocated scratch", e)
	}
	foreign, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	bad := o
	bad.Events = foreign
	if _, e = NewWatcher(bad); e == nil {
		t.Fatal("foreign actual improvement bus accepted")
	}
	bad = o
	bad.Product = nil
	if _, e = NewWatcher(bad); e == nil {
		t.Fatal("missing actual Product accepted")
	}
	bad = o
	bad.Trust = sessionmanager.NewTrustStore(t.TempDir())
	if _, e = NewWatcher(bad); e == nil {
		t.Fatal("foreign captured trust home accepted")
	}
	if e = w.Close(context.Background()); e != nil || !w.ShutdownComplete() {
		t.Fatal(e)
	}
	if e = w.Start(context.Background()); e == nil {
		t.Fatal("closed owner started")
	}
}
func TestWatcherStartsOneImmediateScanThenSourceIntervalAndJoins(t *testing.T) {
	w, _ := privateWatcherFixture(t)
	clock := &stepWatchClock{time.Unix(0, 0), make(chan time.Duration, 4), make(chan struct{})}
	w.clock = clock
	if e := w.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case d := <-clock.sleeps:
		if d != 60*time.Second {
			t.Fatal(d)
		}
	case <-time.After(time.Second):
		t.Fatal("immediate empty scan did not settle")
	}
	if e := w.Start(context.Background()); e == nil {
		t.Fatal("duplicate supervisor")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := w.Close(ctx); e != nil || !w.ShutdownComplete() {
		t.Fatal(e)
	}
}
