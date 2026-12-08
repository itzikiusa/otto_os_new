package automation

import (
	"context"
	"sync"
	"time"
)

type goalBudgetResult struct {
	Expired, Canceled, Panicked bool
	Panic                       any
}

// withinGoalBudget ports the source lazy-future deadline/cleanup boundary.
// The caller already holds one owner reservation while this can add work.
// A Go worker cannot be dropped like a Rust future: after bounded observation
// expires it remains in owner until actual cleanup completes. No caller may
// close the borrowed Store/manager while that owner has unjoined work.
func withinGoalBudget(ctx context.Context, owner *sync.WaitGroup, registry *GoalRegistry, handle *GoalControl, budget, grace time.Duration, work func(context.Context)) goalBudgetResult {
	interrupt := func() { handle.Interrupted.Store(true); registry.Ring() }
	if ctx.Err() != nil {
		interrupt()
		return goalBudgetResult{Canceled: true}
	}
	if budget <= 0 {
		interrupt()
		return goalBudgetResult{Expired: true}
	}
	own, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan goalBudgetResult, 1)
	releaseWorker := reserveGoalWorker(owner, handle)
	go func() {
		defer releaseWorker()
		result := goalBudgetResult{Panicked: true}
		defer func() {
			if result.Panicked {
				result.Panic = recover()
			}
			done <- result
		}()
		work(own)
		result.Panicked = false
	}()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	result := goalBudgetResult{}
	observedCompletion := false
	select {
	case <-ctx.Done():
		result.Canceled = true
	case <-timer.C:
		result.Expired = true
	case completed := <-done:
		// Match source biased deadline priority if both became ready before poll.
		select {
		case <-timer.C:
			result = completed
			observedCompletion = true
			result.Expired = true
		default:
			return completed
		}
	}
	if ctx.Err() != nil {
		result.Canceled = true
		result.Expired = false
	}
	interrupt()
	cancel()
	if observedCompletion {
		return result
	}
	cleanup := time.NewTimer(grace)
	defer cleanup.Stop()
	select {
	case completed := <-done:
		result.Panicked = completed.Panicked
		result.Panic = completed.Panic
	case <-cleanup.C:
	}
	return result
}
