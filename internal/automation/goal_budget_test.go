package automation

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoalBudgetSourceZeroNeverStartsAndCompletionDoesNotInterrupt(t *testing.T) {
	registry := NewGoalRegistry()
	h := NewGoalControl()
	var owner sync.WaitGroup
	owner.Add(1)
	defer owner.Done()
	var started atomic.Bool
	result := withinGoalBudget(context.Background(), &owner, registry, h, 0, time.Second, func(context.Context) { started.Store(true) })
	if !result.Expired || started.Load() || !h.Interrupted.Load() {
		t.Fatal(result, started.Load(), h.Interrupted.Load())
	}
	h = NewGoalControl()
	result = withinGoalBudget(context.Background(), &owner, registry, h, time.Second, time.Second, func(context.Context) { started.Store(true) })
	if result.Expired || result.Panicked || h.Interrupted.Load() || !started.Load() {
		t.Fatal(result, h.Interrupted.Load())
	}
}
func TestGoalBudgetSourceActiveWorkInterruptsAndJoinsCooperativeCleanup(t *testing.T) {
	registry := NewGoalRegistry()
	h := NewGoalControl()
	var owner sync.WaitGroup
	owner.Add(1)
	var cleaned atomic.Bool
	result := withinGoalBudget(context.Background(), &owner, registry, h, 15*time.Millisecond, time.Second, func(ctx context.Context) { <-ctx.Done(); cleaned.Store(true) })
	owner.Done()
	owner.Wait()
	if !result.Expired || !h.Interrupted.Load() || !cleaned.Load() {
		t.Fatal(result, h.Interrupted.Load(), cleaned.Load())
	}
}
func TestGoalBudgetSourceUncooperativeWorkCannotHoldBoundaryButRemainsOwned(t *testing.T) {
	registry := NewGoalRegistry()
	h := NewGoalControl()
	var owner sync.WaitGroup
	owner.Add(1)
	release := make(chan struct{})
	started := time.Now()
	result := withinGoalBudget(context.Background(), &owner, registry, h, 10*time.Millisecond, 10*time.Millisecond, func(context.Context) { <-release })
	if !result.Expired || time.Since(started) > time.Second {
		close(release)
		owner.Done()
		owner.Wait()
		t.Fatal(result)
	}
	owner.Done()
	joined := make(chan struct{})
	go func() { owner.Wait(); close(joined) }()
	select {
	case <-joined:
		close(release)
		t.Fatal("uncooperative worker falsely claimed joined")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-joined:
	case <-time.After(time.Second):
		t.Fatal("released worker not joined")
	}
}
