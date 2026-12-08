package agentrun

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestRecoveryPollingFlagStopsBeforeAttemptWithoutInventingSession(t *testing.T) {
	s := NewService(nil)
	var flag atomic.Bool
	flag.Store(true)
	called := false
	out := s.RunWithRecoveryFlag(context.Background(), 3, nil, &flag, nil, func(context.Context, uint32) RunOutcome { called = true; return RunOutcome{} })
	if called || out.Reason != Stopped || out.SessionID != nil {
		t.Fatalf("pre-canceled outcome %#+v called=%v", out, called)
	}
}
func TestRecoveryPollingFlagDuringFinalFailureHasStoppedReason(t *testing.T) {
	s := NewService(nil)
	var flag atomic.Bool
	out := s.RunWithRecoveryFlag(context.Background(), 1, nil, &flag, nil, func(context.Context, uint32) RunOutcome { flag.Store(true); return RunOutcome{Reason: SessionGone} })
	if out.Reason != Stopped {
		t.Fatalf("late final Stop lost: %#+v", out)
	}
}
func TestRecoveryPollingFlagKeepsFinishedResultAfterLateStop(t *testing.T) {
	s := NewService(nil)
	var flag atomic.Bool
	raw := "completed"
	out := s.RunWithRecoveryFlag(context.Background(), 3, nil, &flag, nil, func(ctx context.Context, _ uint32) RunOutcome {
		flag.Store(true)
		if ctx.Err() != nil {
			t.Error("polling flag became context cancellation")
		}
		return RunOutcome{Raw: &raw}
	})
	if out.Errored() || out.Raw == nil || *out.Raw != raw {
		t.Fatalf("finished result replaced %#+v", out)
	}
}
func TestRecoveryPollingFlagPreservesBackoffBoundary(t *testing.T) {
	s := NewService(nil)
	var flag atomic.Bool
	attempts := 0
	var retryAt time.Time
	backoff := 25 * time.Millisecond
	out := s.RunWithRecoveryFlag(context.Background(), 3, []time.Duration{backoff}, &flag, func(context.Context) bool { retryAt = time.Now(); flag.Store(true); return false }, func(context.Context, uint32) RunOutcome { attempts++; return RunOutcome{Reason: Stuck} })
	if attempts != 1 || out.Reason != Stopped {
		t.Fatalf("flag failed at post-backoff boundary %#+v attempts=%d", out, attempts)
	}
	if retryAt.IsZero() || time.Since(retryAt) < backoff {
		t.Fatal("flag incorrectly interrupted source unconditional retry sleep")
	}
}
func TestRecoveryPollingFlagDistinguishesGiveUpAndZeroAttempts(t *testing.T) {
	s := NewService(nil)
	var flag atomic.Bool
	attempts, giveups := 0, 0
	out := s.RunWithRecoveryFlag(context.Background(), 3, nil, &flag, func(context.Context) bool { giveups++; return true }, func(context.Context, uint32) RunOutcome { attempts++; return RunOutcome{Reason: Exited} })
	if attempts != 1 || giveups != 1 || out.Reason != Superseded {
		t.Fatalf("giveup boundary %#+v attempts=%d giveups=%d", out, attempts, giveups)
	}
	flag.Store(true)
	out = s.RunWithRecoveryFlag(context.Background(), 0, nil, &flag, nil, func(context.Context, uint32) RunOutcome { t.Error("zero attempt ran"); return RunOutcome{} })
	if out.Reason != Stopped {
		t.Fatalf("zero-attempt final Stop %#+v", out)
	}
}
func TestRecoveryLegacyAPIStillDelegatesWithoutPollingFlag(t *testing.T) {
	s := NewService(nil)
	calls := 0
	out := s.RunWithRecovery(context.Background(), 2, nil, nil, func(context.Context, uint32) RunOutcome {
		calls++
		if calls == 1 {
			return RunOutcome{Reason: Exited}
		}
		return RunOutcome{}
	})
	if calls != 2 || out.Errored() {
		t.Fatalf("legacy delegation %#+v calls=%d", out, calls)
	}
}
