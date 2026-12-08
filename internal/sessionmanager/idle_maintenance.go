package sessionmanager

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// StartIdleMaintenance owns a single delayed 60-second sweep loop. Its stop
// cancels accepted work and joins the loop before the caller releases storage.
func (m *Manager) StartIdleMaintenance(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		m.runIdleMaintenance(ctx, ticker.C)
	}()
	var once sync.Once
	return func() { once.Do(func() { cancel(); <-done }) }
}
func (m *Manager) runIdleMaintenance(ctx context.Context, ticks <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok || ctx.Err() != nil {
				return
			}
			if _, err := m.SuspendIdleUnattached(ctx); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "idle session maintenance failed", "error", err)
			}
		}
	}
}
