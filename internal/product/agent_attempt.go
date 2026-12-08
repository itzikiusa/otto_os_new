package product

import (
	"context"
	"otto/internal/core"
	"otto/internal/keyedlocks"
	"otto/internal/runcancel"
	"time"
)

var agentAttemptLocks keyedlocks.Locks[string]

func claimAgentAttempt(id string) (*keyedlocks.Guard[string], error) {
	g, ok := agentAttemptLocks.TryLock(id)
	if !ok {
		return nil, core.Error{Kind: core.Conflict, Detail: "this analysis agent is still running or stopping"}
	}
	return g, nil
}
func drainAgentAttempt(ctx context.Context, id string) (*keyedlocks.Guard[string], error) {
	return agentAttemptLocks.Lock(ctx, id)
}

type agentDrainResult struct {
	guard *keyedlocks.Guard[string]
	err   error
}

// stopAgentAttempt preserves the source's repeated cancellation during the
// admission gap, and queues one drain that bars retries through final row writes.
// stopSession is the source's narrow interrupt action, not a provider runner:
// concrete Runtime callers must resolve and kill the actual manager session.
func stopAgentAttempt(ctx context.Context, reg *runcancel.Registry, id string, stopSession func(context.Context)) (*keyedlocks.Guard[string], error) {
	reg.Signal(id)
	lockCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	drained := make(chan agentDrainResult, 1)
	go func() { g, e := drainAgentAttempt(lockCtx, id); drained <- agentDrainResult{g, e} }()
	received := false
	defer func() {
		if !received {
			cancel()
			result := <-drained
			if result.guard != nil {
				result.guard.Close()
			}
		}
	}()
	for {
		reg.Signal(id)
		// Like the source biased select, a ready drain takes priority over a kill.
		select {
		case result := <-drained:
			received = true
			return result.guard, result.err
		default:
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case result := <-drained:
			timer.Stop()
			received = true
			return result.guard, result.err
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
			select {
			case result := <-drained:
				received = true
				return result.guard, result.err
			default:
			}
			stopSession(ctx)
		}
	}
}
