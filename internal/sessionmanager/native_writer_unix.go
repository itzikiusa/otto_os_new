//go:build darwin || linux

package sessionmanager

import (
	"context"
	"errors"
	"time"
)

var errNativeRegistryBusy = errors.New("native registry fence busy")

// Wait for canonical SQL writer admission without Manager.mu. Once admitted,
// TryLock either takes the short registry/generation fence or immediately
// releases admission before retrying. No blocking writer -> Manager.mu edge is
// introduced alongside any older Manager.mu -> repository paths. Every native
// callback is synchronous and receives this scope only for its direct reads /
// writes; the scoped context never reaches process lifetime or goroutines.
func (m *Manager) withNativeWriter(ctx context.Context, write func(context.Context) error) error {
	for {
		e := m.repo.Pool().WithWriteScope(ctx, func(scoped context.Context) error {
			if !m.mu.TryLock() {
				return errNativeRegistryBusy
			}
			defer m.mu.Unlock()
			if e := scoped.Err(); e != nil {
				return e
			}
			return write(scoped)
		})
		if !errors.Is(e, errNativeRegistryBusy) {
			return e
		}
		timer := time.NewTimer(5 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
