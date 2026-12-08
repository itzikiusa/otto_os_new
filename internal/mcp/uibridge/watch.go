package uibridge

import (
	"context"
	"errors"
	"otto/internal/events"
	"sync"
)

// WatchSessionRemovals is explicitly composed once at boot, using the actual
// shared event bus. Stop cancels and joins its receiver before returning.
func (b *Bridge) WatchSessionRemovals(ctx context.Context, bus *events.Bus) (func(), error) {
	if ctx == nil || bus == nil {
		return nil, errors.New("UI session watcher requires actual lifetime and event bus")
	}
	lifetime, cancel := context.WithCancel(ctx)
	subscription := bus.Subscribe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer subscription.Close()
		for {
			event, err := subscription.Recv(lifetime)
			if err != nil {
				var lag *events.LaggedError
				if errors.As(err, &lag) {
					continue
				}
				return
			}
			switch e := event.(type) {
			case events.SessionRemoved:
				b.CancelSession(e.SessionID, "session_removed", UIError{Code: "cancelled_by_user", Message: "the session was removed"})
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(cancel); <-done }, nil
}
