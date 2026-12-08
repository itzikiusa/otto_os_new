package app

import (
	"context"
	"encoding/json"
	"sync"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

// The actual native Host implements this existing Go-only boundary. Keeping
// its port narrow permits portable adapter tests without exposing Host drivers.
type nativeBoundaryHost interface {
	WithNativeCaller(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error
	Deliver(context.Context, bridge.EventTarget, string, json.RawMessage) error
	Events() *bridge.EventRouter
	Attach(string, string, nativebridge.NativeView) (bridge.EventTarget, error)
	CurrentTarget(uint64) (bridge.EventTarget, error)
	Detach(bridge.EventTarget) error
}

var _ nativeBoundaryHost = (*nativebridge.Host)(nil)

// This resolver exists only in Go. It is never placed in Wails Bind or selected
// by page metadata. Both interfaces re-enter the same nativebridge host.
type nativeBoundary struct {
	mu   sync.RWMutex
	host nativeBoundaryHost
}

func (b *nativeBoundary) get() (nativeBoundaryHost, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.host == nil {
		return nil, bridge.ErrUnavailable
	}
	// The original concrete field treated a nil *Host as unavailable. Preserve
	// that meaning after narrowing the port, including interface assignment.
	if host, ok := b.host.(*nativebridge.Host); ok && host == nil {
		return nil, bridge.ErrUnavailable
	}
	return b.host, nil
}
func (b *nativeBoundary) WithNativeCaller(ctx context.Context, c bridge.Caller, fn func(nativebridge.NativeView) error) error {
	h, err := b.get()
	if err != nil {
		return err
	}
	return h.WithNativeCaller(ctx, c, fn)
}

// Joined access must reach the original Host's acknowledged callback owner.
// An ordinary resolver cannot turn cancellation into proof of native return.
func (b *nativeBoundary) WithNativeCallerJoined(ctx context.Context, c bridge.Caller, fn func(nativebridge.NativeView) error) error {
	h, err := b.get()
	if err != nil {
		return err
	}
	joined, ok := h.(interface {
		WithNativeCallerJoined(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error
	})
	if !ok {
		return nativebridge.ErrPlatform
	}
	return joined.WithNativeCallerJoined(ctx, c, fn)
}

// Read ownership through the original Host, without falling back to a native
// callback that could be queued behind the operation being inspected.
func (b *nativeBoundary) OwnsCaller(c bridge.Caller) bool {
	if b == nil {
		return false
	}
	h, err := b.get()
	if err != nil {
		return false
	}
	owner, ok := h.(interface{ OwnsCaller(bridge.Caller) bool })
	return ok && owner.OwnsCaller(c)
}

func (b *nativeBoundary) Deliver(ctx context.Context, target bridge.EventTarget, name string, payload json.RawMessage) error {
	h, err := b.get()
	if err != nil {
		return err
	}
	return h.Deliver(ctx, target, name, payload)
}

func (b *nativeBoundary) BrowserURL(ctx context.Context, owner, id, url string) error {
	h, err := b.get()
	if err != nil {
		return err
	}
	return h.Events().BrowserURL(ctx, owner, id, url)
}
func (b *nativeBoundary) BrowserNewTab(ctx context.Context, owner, url string) error {
	h, err := b.get()
	if err != nil {
		return err
	}
	return h.Events().BrowserNewTab(ctx, owner, url)
}

func (b *nativeBoundary) TrayShown(ctx context.Context) error {
	h, err := b.get()
	if err != nil {
		return err
	}
	return h.Events().TrayShown(ctx)
}

func (b *nativeBoundary) BarShown(ctx context.Context, width, height float64) error {
	h, err := b.get()
	if err != nil {
		return err
	}
	return h.Events().BarShown(ctx, width, height)
}
func (b *nativeBoundary) BarHidden(ctx context.Context) error {
	h, err := b.get()
	if err != nil {
		return err
	}
	return h.Events().BarHidden(ctx)
}
func (b *nativeBoundary) AssistantVoice(ctx context.Context, pressed bool) error {
	h, err := b.get()
	if err != nil {
		return err
	}
	return h.Events().AssistantVoice(ctx, pressed)
}
