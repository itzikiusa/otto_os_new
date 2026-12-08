package automation

import (
	"context"
	"otto/internal/agentrun"
)

type goalExecutorFinished struct {
	out      agentrun.RunOutcome
	panicked bool
	payload  any
}

func goalSelectExecutorResult(parent, phase context.Context, h *GoalControl, done <-chan goalExecutorFinished) goalExecutorFinished {
	stopped := func() bool { return parent.Err() != nil || h.Interrupted.Load() }
	failure := func(reason agentrun.FailReason) goalExecutorFinished {
		return goalExecutorFinished{out: agentrun.RunOutcome{Reason: reason}}
	}
	// Source's biased select polls interruption before an already ready result.
	// Parent cancellation is the Go lifetime equivalent of dropping that future.
	if stopped() {
		return failure(agentrun.Stopped)
	}
	var result goalExecutorFinished
	select {
	case result = <-done:
	default:
		select {
		case result = <-done:
		case <-phase.Done():
			// Tokio's timeout polls its inner future before the elapsed deadline.
			select {
			case result = <-done:
			default:
				result = failure(agentrun.Timeout)
			}
		}
	}
	if stopped() {
		return failure(agentrun.Stopped)
	}
	return result
}
