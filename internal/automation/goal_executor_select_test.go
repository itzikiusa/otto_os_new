package automation

import (
	"context"
	"otto/internal/agentrun"
	"testing"
)

// Source goal_loop.rs1946 uses biased cancellation before ready completion.
// These are real ready channels/atomic flags, with no provider/process fixture.
func TestGoalExecutorSourceInterruptedWinsAlreadyReadyResultAndPanic(t *testing.T) {
	for _, panicked := range []bool{false, true} {
		h := NewGoalControl()
		h.Interrupted.Store(true)
		raw := `{"summary":"ready completion"}`
		done := make(chan goalExecutorFinished, 1)
		done <- goalExecutorFinished{out: agentrun.RunOutcome{Raw: &raw}, panicked: panicked, payload: "private ready panic"}
		result := goalSelectExecutorResult(context.Background(), context.Background(), h, done)
		if result.panicked || result.out.Raw != nil || result.out.Reason != agentrun.Stopped {
			t.Fatal("ready completion beat source interruption", result)
		}
	}
}
func TestGoalExecutorSourceReadyCompletionKeepsPayloadWithoutStop(t *testing.T) {
	raw := `{"summary":"ready completion"}`
	done := make(chan goalExecutorFinished, 1)
	done <- goalExecutorFinished{out: agentrun.RunOutcome{Raw: &raw}}
	result := goalSelectExecutorResult(context.Background(), context.Background(), NewGoalControl(), done)
	if result.out.Raw == nil || *result.out.Raw != raw {
		t.Fatal(result)
	}
}

func TestGoalExecutorSourceTimeoutPollsReadyInnerBeforeDeadline(t *testing.T) {
	phase, cancel := context.WithCancel(context.Background())
	cancel()
	raw := `{"summary":"ready completion"}`
	done := make(chan goalExecutorFinished, 1)
	done <- goalExecutorFinished{out: agentrun.RunOutcome{Raw: &raw}}
	result := goalSelectExecutorResult(context.Background(), phase, NewGoalControl(), done)
	if result.out.Raw == nil {
		t.Fatal("phase deadline beat already complete inner result", result)
	}
	result = goalSelectExecutorResult(context.Background(), phase, NewGoalControl(), make(chan goalExecutorFinished))
	if result.out.Reason != agentrun.Timeout {
		t.Fatal(result)
	}
	parent, stop := context.WithCancel(context.Background())
	stop()
	done <- goalExecutorFinished{out: agentrun.RunOutcome{Raw: &raw}}
	result = goalSelectExecutorResult(parent, phase, NewGoalControl(), done)
	if result.out.Raw != nil || result.out.Reason != agentrun.Stopped {
		t.Fatal("canceled owner accepted result", result)
	}
}
