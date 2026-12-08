package agentrun

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"time"
)

func artifactSubdir(main, psid string) string {
	return filepath.Join(filepath.Dir(main), psid, "subagents")
}

// RunWithRecovery preserves the source attempt boundary: real callers create
// and prompt each attempt; this loop owns retirement, bounded retry and stop.
func (s *Service) RunWithRecovery(ctx context.Context, maxAttempts uint32, backoff []time.Duration, giveUp func(context.Context) bool, attempt func(context.Context, uint32) RunOutcome) RunOutcome {
	return s.RunWithRecoveryFlag(ctx, maxAttempts, backoff, nil, giveUp, attempt)
}

// RunWithRecoveryFlag adds the source optional polling cancel flag. It is
// checked at attempt/backoff/final-failure boundaries; it does not cancel a
// successful finished result or turn an in-progress attempt context into Stop.
func (s *Service) RunWithRecoveryFlag(ctx context.Context, maxAttempts uint32, backoff []time.Duration, flag *atomic.Bool, giveUp func(context.Context) bool, attempt func(context.Context, uint32) RunOutcome) RunOutcome {
	canceled := func() bool { return ctx.Err() != nil || (flag != nil && flag.Load()) }
	last := RunOutcome{Reason: Exited}
	kill := func() {
		if last.SessionID != nil {
			_ = s.manager.KillSession(context.WithoutCancel(ctx), *last.SessionID)
		}
	}
	for i := uint32(0); i < maxAttempts; i++ {
		if canceled() {
			kill()
			last.Reason = Stopped
			return last
		}
		if i > 0 {
			if giveUp != nil && giveUp(ctx) {
				kill()
				last.Reason = Superseded
				return last
			}
			kill()
			if len(backoff) > 0 {
				idx := min(int(i-1), len(backoff)-1)
				if waitTurn(ctx, backoff[idx]) != nil {
					last.Reason = Stopped
					return last
				}
			}
			if canceled() {
				last.Reason = Stopped
				return last
			}
		}
		outcome := attempt(ctx, i)
		if !outcome.Errored() {
			return outcome
		}
		last = outcome
	}
	if canceled() {
		last.Reason = Stopped
	}
	if RetireAfterFinalFailure(last.Reason) {
		kill()
	}
	return last
}
