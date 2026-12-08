package panes

import (
	"context"
	"encoding/json"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"sync"
	"sync/atomic"
)

// NativeOptions supplies the host-owned local asset origin. Child configurations
// inherit the actual registered host's scheme handler/data store, while their
// user-content controllers and privilege registrations are always distinct.
type NativeOptions struct{ Origin string }
type nativePlatform interface {
	bind(string, string, nativebridge.NativeView) error
	execute(context.Context, string, any) (json.RawMessage, error)
	close(context.Context) error
}
type Backend struct {
	quitting atomic.Bool
	mu       sync.RWMutex
	platform nativePlatform
	host     *nativebridge.Host
	service  *Service
	children map[string]uint64
	origin   string
}

func NewNative(options NativeOptions) (*Backend, error) {
	origin := options.Origin
	if origin == "" {
		origin = "wails://wails"
	}
	if origin != "wails://wails" && origin != "otto://app" {
		return nil, bridge.ErrUnauthorized
	}
	backend := &Backend{children: map[string]uint64{}, origin: origin}
	platform, err := newNativePlatform(backend)
	if err != nil {
		return nil, err
	}
	backend.platform = platform
	return backend, nil
}

// BindHost must run in the actual native-ready callback. Pointer identity is
// verified natively, including WKWebView.window. No lookup by title is used.
func (b *Backend) BindHost(label string, view nativebridge.NativeView) error {
	if !hostLabel(label) {
		return bridge.ErrUnauthorized
	}
	return b.platform.bind(label, b.origin, view)
}
func (b *Backend) BindBridge(host *nativebridge.Host) { b.mu.Lock(); b.host = host; b.mu.Unlock() }
func (b *Backend) BindService(service *Service)       { b.mu.Lock(); b.service = service; b.mu.Unlock() }
func (b *Backend) Close(ctx context.Context) error    { b.MarkQuitting(); return b.platform.close(ctx) }
func (b *Backend) exec(ctx context.Context, operation string, args any) error {
	_, err := b.platform.execute(ctx, operation, args)
	return err
}
func (b *Backend) CreateChild(ctx context.Context, spec ChildSpec) error {
	b.mu.RLock()
	host := b.host
	b.mu.RUnlock()
	if host == nil {
		return bridge.ErrUnavailable
	}
	return b.exec(ctx, "create-child", spec)
}
func (b *Backend) Layout(ctx context.Context, value ChildLayout) error {
	return b.exec(ctx, "layout", value)
}
func (b *Backend) Snapshot(ctx context.Context, label string) (WindowSnapshot, error) {
	raw, err := b.platform.execute(ctx, "snapshot", map[string]any{"label": label})
	var value WindowSnapshot
	if err == nil {
		err = json.Unmarshal(raw, &value)
	}
	return value, err
}
func (b *Backend) CreateCompanion(ctx context.Context, host string) error {
	return b.exec(ctx, "create-companion", map[string]any{"host": host})
}
func (b *Backend) Reparent(ctx context.Context, host, target string) error {
	return b.exec(ctx, "reparent", map[string]any{"host": host, "target": target})
}
func (b *Backend) PreparePrimary(ctx context.Context, host string) error {
	return b.exec(ctx, "prepare-primary", map[string]any{"label": host})
}
func (b *Backend) Fit(ctx context.Context, label string, frame Frame) error {
	return b.exec(ctx, "fit", map[string]any{"label": label, "frame": frame})
}
func (b *Backend) RestoreHost(ctx context.Context, host string, snapshot WindowSnapshot) error {
	return b.exec(ctx, "restore", map[string]any{"label": host, "snapshot": snapshot})
}
func (b *Backend) WindowAction(ctx context.Context, label, action string, monitor *uint64) error {
	return b.exec(ctx, "action", map[string]any{"label": label, "action": action, "monitor": monitor})
}
func (b *Backend) Show(ctx context.Context, label string) error {
	return b.exec(ctx, "show", map[string]any{"label": label})
}
func (b *Backend) Focus(ctx context.Context, label string) error {
	return b.exec(ctx, "focus", map[string]any{"label": label})
}
func (b *Backend) DestroyCompanion(ctx context.Context, host string) error {
	return b.exec(ctx, "destroy-companion", map[string]any{"host": host})
}
func (b *Backend) CloseChild(ctx context.Context, host string) error {
	return b.exec(ctx, "close-child", map[string]any{"host": host})
}
func (b *Backend) Monitors(ctx context.Context, label string) ([]bridge.PaneMonitor, error) {
	raw, err := b.platform.execute(ctx, "monitors", map[string]any{"label": label})
	var value []bridge.PaneMonitor
	if err == nil {
		err = json.Unmarshal(raw, &value)
	}
	return value, err
}

var _ Native = (*Backend)(nil)

// MarkQuitting is an explicit application-lifecycle input. Call it before the
// host asks AppKit/Wails to terminate; a page cannot set or clear this flag.
func (b *Backend) MarkQuitting() { b.quitting.Store(true) }
func (b *Backend) closeRequested(label string) bool {
	b.mu.RLock()
	service := b.service
	b.mu.RUnlock()
	return service != nil && service.InterceptClose(label, b.quitting.Load())
}

// FocusedWindow resolves only provider-owned native windows/views. Empty means
// this provider owns no active key window; no persisted/page label is consulted.
func (b *Backend) FocusedWindow(ctx context.Context) (string, error) {
	raw, err := b.platform.execute(ctx, "focused-window", nil)
	if err != nil {
		return "", err
	}
	var label string
	if err = json.Unmarshal(raw, &label); err != nil {
		return "", err
	}
	return label, nil
}
