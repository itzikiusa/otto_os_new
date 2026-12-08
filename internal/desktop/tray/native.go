package tray

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"unsafe"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
)

type PanelFactory interface {
	Windows(context.Context) ([]windows.Window, error)
	CreateView(context.Context, windows.ViewSpec) error
	Close(context.Context, string) error
}
type ShownEvents interface{ TrayShown(context.Context) error }
type NativeEvent struct{ Kind, MenuID string }
type NativeOptions struct {
	Factory PanelFactory
	Events  ShownEvents
	// Event is delivered outside the native callback stack. Owners route left,
	// blur and menu actions to Service; unavailable actions must remain errors.
	Event func(NativeEvent)
	// CheckPanelLease rechecks the host's current native view/generation lease.
	// It runs on AppKit immediately before a borrowed observation callback.
	CheckPanelLease func(context.Context) error
}

// NativeState is borrowed only during WithNativeState on AppKit. A callback
// must not retain these pointers, expose them to JavaScript, or use them later.
type NativeState struct {
	StatusItem unsafe.Pointer
	Menu       unsafe.Pointer
	Panel      nativebridge.NativeView
}

func (b *Backend) WithNativeState(ctx context.Context, fn func(NativeState) error) error {
	if err := b.ready(ctx); err != nil {
		return err
	}
	if b.options.CheckPanelLease == nil || fn == nil {
		return bridge.ErrUnavailable
	}
	platform, ok := b.platform.(interface {
		observe(context.Context, func(NativeState) error) error
	})
	if !ok {
		return nativebridge.ErrPlatform
	}
	return platform.observe(ctx, fn)
}

type nativePlatform interface {
	execute(context.Context, string, any) (json.RawMessage, error)
	bind(nativebridge.NativeView) error
	next(func())
	close(context.Context) error
}
type Backend struct {
	options  NativeOptions
	platform nativePlatform
	creating sync.Mutex
	closed   atomic.Bool
	panel    atomic.Bool
}

var _ Native = (*Backend)(nil)

func NewNative(options NativeOptions) (*Backend, error) {
	if options.Factory == nil || options.Events == nil {
		return nil, bridge.ErrUnavailable
	}
	b := &Backend{options: options}
	p, err := newNativePlatform(b)
	if err != nil {
		return nil, err
	}
	b.platform = p
	return b, nil
}
func (b *Backend) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.closed.Load() {
		return bridge.ErrUnavailable
	}
	return nil
}
func (b *Backend) execute(ctx context.Context, op string, args any, out any) error {
	if err := b.ready(ctx); err != nil {
		return err
	}
	raw, err := b.platform.execute(ctx, op, args)
	if err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// Start must run after AppKit is initialized. Construction itself allocates no
// status item or window, allowing pre-Wails ownership setup and clean failure.
func (b *Backend) Start(ctx context.Context) error {
	return b.execute(ctx, "start", Status{Glyph: Idle, RGBA: Render(Idle), Template: true, Tooltip: "Otto"}, nil)
}

// BindPanel accepts only host-owned handles from the factory's Created hook.
// The native implementation verifies NSPanel/WKWebView attachment on AppKit.
func (b *Backend) BindPanel(label string, view nativebridge.NativeView) error {
	if label != PopoverLabel || view.Window == nil || view.WebView == nil {
		return errors.New("invalid native tray panel")
	}
	if err := b.ready(context.Background()); err != nil {
		return err
	}
	if err := b.platform.bind(view); err != nil {
		return err
	}
	b.panel.Store(true)
	return nil
}
func (b *Backend) EnsurePanel(ctx context.Context) error {
	if err := b.ready(ctx); err != nil {
		return err
	}
	b.creating.Lock()
	defer b.creating.Unlock()
	if err := b.ready(ctx); err != nil {
		return err
	}
	live, err := b.options.Factory.Windows(ctx)
	if err != nil {
		return err
	}
	for _, view := range live {
		if view.Label == PopoverLabel {
			b.panel.Store(true)
			return nil
		}
	}
	spec, err := windows.NewViewSpec(windows.RoleTray, PopoverLabel, "wails://wails/index.html#/tray", "Otto")
	if err != nil {
		return err
	}
	if err := b.options.Factory.CreateView(ctx, spec); err != nil {
		return err
	}
	b.panel.Store(true)
	return nil
}
func (b *Backend) HasTray(ctx context.Context) (bool, error) {
	var result bool
	err := b.execute(ctx, "has-tray", nil, &result)
	return result, err
}
func (b *Backend) UpdateStatus(ctx context.Context, status Status) error {
	return b.execute(ctx, "status", status, nil)
}
func (b *Backend) PanelVisible(ctx context.Context) (bool, error) {
	var result bool
	err := b.execute(ctx, "visible", nil, &result)
	return result, err
}
func (b *Backend) IconRect(ctx context.Context) (*Rect, error) {
	var result *Rect
	err := b.execute(ctx, "icon-rect", nil, &result)
	return result, err
}
func (b *Backend) Monitors(ctx context.Context) ([]Monitor, error) {
	var result []Monitor
	err := b.execute(ctx, "monitors", nil, &result)
	return result, err
}
func (b *Backend) ShowPanel(ctx context.Context, point *Point) error {
	return b.execute(ctx, "show", point, nil)
}
func (b *Backend) HidePanel(ctx context.Context) error { return b.execute(ctx, "hide", nil, nil) }
func (b *Backend) EmitShown(ctx context.Context) error {
	if err := b.ready(ctx); err != nil {
		return err
	}
	return b.options.Events.TrayShown(ctx)
}
func (b *Backend) NextTurn(fn func()) {
	if !b.closed.Load() {
		b.platform.next(func() {
			if !b.closed.Load() {
				fn()
			}
		})
	}
}
func (b *Backend) Close(ctx context.Context) error {
	if b.closed.Load() {
		return nil
	}
	// Disable native callbacks before the panel factory can destroy its objects.
	if err := b.platform.close(ctx); err != nil {
		return err
	}
	b.closed.Store(true)
	// A constructor-only owner has no panel to inventory or close. In
	// particular, its factory may not be bound and no AppKit loop may exist.
	if !b.panel.Load() {
		return nil
	}
	live, err := b.options.Factory.Windows(ctx)
	if err != nil {
		return err
	}
	for _, view := range live {
		if view.Label == PopoverLabel {
			return b.options.Factory.Close(ctx, PopoverLabel)
		}
	}
	return nil
}
