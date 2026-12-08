//go:build darwin && cgo

package app

import (
	"context"
	"log"

	"otto/internal/desktop/backgroundstate"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

func (s *windowSet) bindPrimaryBackground(ctx context.Context, host *nativebridge.Host, view nativebridge.NativeView) error {
	s.mu.Lock()
	id := s.targets["main"]
	s.mu.Unlock()
	if id == 0 {
		return bridge.ErrUnavailable
	}
	target, err := host.CurrentTarget(id)
	if err != nil {
		return err
	}
	owner := backgroundstate.New(backgroundstate.NewNativeSource(view), host.Events().WindowBackgroundState)
	return handoffPrimaryBackground(ctx, host, target, owner, func(err error) {
		log.Printf("native primary background snapshot unavailable: %v", err)
	})
}
