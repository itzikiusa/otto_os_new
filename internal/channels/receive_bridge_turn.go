package channels

import (
	"context"
	"time"
)

// acquireChannelTurn sends at most one queued notice without dropping position.
func acquireChannelTurn[K comparable](ctx context.Context, ticket *receiveTicket[K], after time.Duration, notice func()) error {
	// Source Queued.now bypasses the timer for an already-owned guard.
	select {
	case <-ticket.ready:
		return nil
	default:
	}
	timer := time.NewTimer(after)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ticket.ready:
		return nil
	case <-timer.C:
		notice()
		return ticket.Wait(ctx)
	}
}

// holdChannelTurn releases on Final/stopped mirror, cancellation or a source
// idle probe. The first probe waits a full interval after the just-started turn.
func holdChannelTurn(ctx context.Context, done <-chan struct{}, idle func() bool, poll time.Duration) (bool, error) {
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-done:
			return false, nil
		case <-ticker.C:
			if idle() {
				return true, nil
			}
		}
	}
}
