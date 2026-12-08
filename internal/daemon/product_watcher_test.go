package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/improve"
	"otto/internal/orchestrator"
	"otto/internal/sessionmanager"
)

func TestProductWatcherHelperBorrowsExactHTTPImprovementAndLifecycle(t *testing.T) {
	f, o := privateProductHost(t)
	ctx := context.Background()
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: "never-execute-product-watcher", Home: o.Home, ScratchRoot: filepath.Join(t.TempDir(), "scratch"), Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close()
	orch := orchestrator.NewOrchestrator(runner)
	producer, e := improve.NewRealProposalProducer(orch)
	if e != nil {
		t.Fatal(e)
	}
	makeEngine := func() *improve.Engine {
		feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: f.store, Events: f.bus, Home: o.Home, LibraryRoot: t.TempDir(), Producer: producer})
		if e != nil {
			t.Fatal(e)
		}
		engine, e := improve.NewEngine(ctx, improve.EngineOptions{Feedback: feedback})
		if e != nil {
			t.Fatal(e)
		}
		if e = engine.Close(ctx); e != nil {
			t.Fatal(e)
		}
		return engine
	}
	selected, foreign := makeEngine(), makeEngine()
	o.Improvement = selected
	owner, e := composeProduct(ctx, f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(ctx)
	trust := sessionmanager.NewTrustStore(o.Home)
	if _, e = composeProductWatcher(owner, f.store, f.bus, orch, foreign, trust, "codex"); e == nil {
		t.Fatal("same-store/bus foreign HTTP improvement owner accepted")
	}
	if _, e = composeProductWatcher(owner, f.store, f.bus, orch, selected, sessionmanager.NewTrustStore(t.TempDir()), "claude"); e == nil {
		t.Fatal("foreign trust owner accepted")
	}
	watcher, e := composeProductWatcher(owner, f.store, f.bus, orch, selected, trust, "codex")
	if e != nil {
		t.Fatal(e)
	}
	defer watcher.Close(ctx)
	_, scratch := orch.UntrustedTrustTarget()
	if _, e = os.Stat(scratch); !os.IsNotExist(e) {
		t.Fatal("constructor started work", e)
	}
	if e = watcher.Start(); e != nil {
		t.Fatal(e)
	}
	bounded, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if e = watcher.Close(bounded); e != nil || !watcher.ShutdownComplete() {
		t.Fatal(e)
	}
	if e = watcher.Start(); e == nil {
		t.Fatal("joined watcher restarted")
	}
	if _, e = composeProductWatcher(nil, f.store, f.bus, orch, selected, trust, "claude"); e == nil {
		t.Fatal("missing Product owner accepted")
	}
	after, e := composeProductWatcher(owner, f.store, f.bus, orch, selected, trust, "claude")
	if e != nil {
		t.Fatal(e)
	}
	defer after.Close(ctx)
	if e = owner.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if e = after.Start(); e == nil {
		t.Fatal("closed Product lifetime started watcher")
	}
}
