// Package snip supplies the shell's three source snip commands. Capture and
// content remain daemon/SPA responsibilities; no successful editor is invented.
package snip

import (
	"context"
	"errors"
	"otto/internal/desktop/bridge"
	"sync/atomic"
)

type ShortcutRegistry interface {
	AccelFor(context.Context, string) (string, error)
	Set(context.Context, string, string) error
}

// EditorWindows must create a real shared-registry wN window, safely pre-route
// it before the first script and preserve source geometry/focus/label behavior.
// The native provider is a separate implementation/verification gate.
type EditorWindows interface {
	CreateSnipWindow(context.Context, string) error
}
type Service struct {
	registry ShortcutRegistry
	windows  EditorWindows
	closed   atomic.Bool
}

var _ bridge.SnipService = (*Service)(nil)

func New(registry ShortcutRegistry, windows EditorWindows) *Service {
	return &Service{registry: registry, windows: windows}
}
func (s *Service) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed.Load() {
		return bridge.ErrUnavailable
	}
	return nil
}
func (s *Service) SnipGetShortcut(ctx context.Context) (string, error) {
	if err := s.ready(ctx); err != nil {
		return "", err
	}
	if s.registry == nil {
		return "", bridge.ErrUnavailable
	}
	return s.registry.AccelFor(ctx, "snip")
}
func (s *Service) SnipSetShortcut(ctx context.Context, accel string) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	if s.registry == nil {
		return bridge.ErrUnavailable
	}
	return s.registry.Set(ctx, "snip", accel)
}
func ValidID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, b := range []byte(id) {
		if !(b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9') {
			return false
		}
	}
	return true
}
func (s *Service) OpenSnipWindow(ctx context.Context, id string) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	if !ValidID(id) {
		return errors.New("invalid snip id")
	}
	if s.windows == nil {
		return bridge.ErrUnavailable
	}
	return s.windows.CreateSnipWindow(ctx, id)
}
func (s *Service) Close() { s.closed.Store(true) }
