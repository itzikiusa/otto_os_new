package sessionmanager

import (
	"context"
	"time"
)

// Unlike spawning a goroutine around Mutex.Lock, this leaves no waiter after
// lifetime cancellation. Context owns acquisition only: a successful lease is
// released exclusively by the caller after the actual pipe write, never by an
// acquisition-context cancellation after success.
func lockNativeControl(ctx context.Context, s *sessionState) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if s.control.TryLock() {
		if e := ctx.Err(); e != nil {
			s.control.Unlock()
			return e
		}
		return nil
	}
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if s.control.TryLock() {
				if e := ctx.Err(); e != nil {
					s.control.Unlock()
					return e
				}
				return nil
			}
		}
	}
}
