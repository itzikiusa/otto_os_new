package automation

import (
	"context"
	"otto/internal/chronotime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoalControlSourceSpentBudgetAndSupersede(t *testing.T) {
	now := chronotime.Now()
	loop := GoalLoop{Limits: GoalLoopLimits{MaxRuntimeSecs: 10}, ElapsedSecs: 10}
	if remainingGoalRuntime(loop, now) != 0 || admitGoalStart(GoalDraft, 0) || admitGoalStart(GoalStopped, time.Second) || !admitGoalStart(GoalPaused, time.Second) || !admitGoalStart(GoalDraft, time.Second) {
		t.Fatal("source start gates")
	}
	loop.ElapsedSecs = 0
	loop.Limits.MaxRuntimeSecs = ^uint64(0)
	if remainingGoalRuntime(loop, now) != 4*time.Hour {
		t.Fatal("source hardcap")
	}
	registry := NewGoalRegistry()
	old := registry.replace("private", NewGoalControl())
	if old != nil {
		t.Fatal(old)
	}
	first := registry.current("private")
	second := NewGoalControl()
	registry.replace("private", second)
	if !first.Cancel.Load() || !first.Interrupted.Load() || first.Paused.Load() {
		t.Fatal("supersede must interrupt exact old controller")
	}
	if registry.deregister("private", first) || !registry.isCurrent("private", second) {
		t.Fatal("old controller removed replacement")
	}
	if e := registry.RequireIdle("private"); e == nil {
		t.Fatal("live controller appears idle")
	}
	if !registry.deregister("private", second) {
		t.Fatal("current removal failed")
	}
	must(t, registry.RequireIdle("private"))
}
func TestGoalControlFlagBellWakeAndSilentStoreBackstop(t *testing.T) {
	for _, ring := range []bool{true, false} {
		t.Run(map[bool]string{true: "bell", false: "backstop"}[ring], func(t *testing.T) {
			registry := NewGoalRegistry()
			var raised atomic.Bool
			done := make(chan error, 1)
			observed := make(chan struct{})
			var once sync.Once
			predicate := func() bool {
				value := raised.Load()
				if !value {
					once.Do(func() { close(observed) })
				}
				return value
			}
			go func() { done <- registry.untilFlagEvery(context.Background(), predicate, 20*time.Millisecond) }()
			<-observed
			raised.Store(true)
			if ring {
				registry.Ring()
			}
			select {
			case e := <-done:
				must(t, e)
			case <-time.After(time.Second):
				t.Fatal("flag waiter remained asleep")
			}
		})
	}
	registry := NewGoalRegistry()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := registry.UntilFlag(ctx, func() bool { return false }); e != context.Canceled {
		t.Fatal(e)
	}
}
func TestGoalControlOperationSerializesSameLoopWithoutBlockingOthers(t *testing.T) {
	registry := NewGoalRegistry()
	first, e := registry.Operation(context.Background(), "one")
	must(t, e)
	other, e := registry.Operation(context.Background(), "two")
	must(t, e)
	other()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if release, e := registry.Operation(ctx, "one"); e == nil {
		release()
		t.Fatal("canceled operation admitted")
	}
	queuedCtx, queuedCancel := context.WithCancel(context.Background())
	queuedDone := make(chan error, 1)
	go func() {
		release, e := registry.Operation(queuedCtx, "one")
		if release != nil {
			release()
		}
		queuedDone <- e
	}()
	until := time.Now().Add(time.Second)
	for {
		registry.mu.Lock()
		refs := registry.operations["one"].refs
		registry.mu.Unlock()
		if refs == 2 {
			break
		}
		if time.Now().After(until) {
			queuedCancel()
			first()
			t.Fatal("operation never queued")
		}
		time.Sleep(time.Millisecond)
	}
	queuedCancel()
	if e := <-queuedDone; e != context.Canceled {
		t.Fatal(e)
	}
	entered := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		release, e := registry.Operation(context.Background(), "one")
		if e != nil {
			t.Error(e)
			return
		}
		defer release()
		close(entered)
	}()
	select {
	case <-entered:
		t.Fatal("same-loop operation raced")
	case <-time.After(15 * time.Millisecond):
	}
	first()
	first()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("operation not released")
	}
	// A fresh acquisition must also leave no registry entry after release.
	release, e := registry.Operation(context.Background(), "one")
	must(t, e)
	release()
	registry.mu.Lock()
	n := len(registry.operations)
	registry.mu.Unlock()
	if n != 0 {
		t.Fatal("operation entries retained", n)
	}
}
func TestGoalControlBroadcastHasNoLostWakeAtRegistrationBoundary(t *testing.T) {
	registry := NewGoalRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		var raised atomic.Bool
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if e := registry.untilFlagEvery(ctx, raised.Load, 10*time.Second); e != nil {
				t.Error(e)
			}
		}()
		raised.Store(true)
		registry.Ring()
	}
	wg.Wait()
}
