package bar

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
	"sync"
	"sync/atomic"
)

type PanelFactory interface {
	Windows(context.Context) ([]windows.Window, error)
	CreateView(context.Context, windows.ViewSpec) error
	Close(context.Context, string) error
}
type NativeOptions struct {
	Factory PanelFactory
	// This host-only lease check runs on AppKit immediately before borrowed
	// observation. It must resolve the actual current native host generation.
	CheckPanelLease func(context.Context) error
}
type nativePlatform interface {
	execute(context.Context, string, any) (json.RawMessage, error)
	bind(nativebridge.NativeView) error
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
	if options.Factory == nil {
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
func (b *Backend) execute(ctx context.Context, op string, args, out any) error {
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

// Called with explicit factory-created handles on AppKit before navigation.
func (b *Backend) BindPanel(label string, view nativebridge.NativeView) error {
	if label != Label || view.Window == nil || view.WebView == nil {
		return errors.New("invalid native bar panel")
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
		if view.Label == Label {
			b.panel.Store(true)
			return nil
		}
	}
	spec, err := windows.NewViewSpec(windows.RoleBar, Label, "wails://wails/index.html#/bar", "Otto Assistant")
	if err != nil {
		return err
	}
	if err = b.options.Factory.CreateView(ctx, spec); err != nil {
		return err
	}
	b.panel.Store(true)
	return nil
}
func (b *Backend) Exists(ctx context.Context) (bool, error) {
	var v bool
	err := b.execute(ctx, "exists", nil, &v)
	return v, err
}
func (b *Backend) Visible(ctx context.Context) (bool, error) {
	var v bool
	err := b.execute(ctx, "visible", nil, &v)
	return v, err
}
func (b *Backend) CursorAnchor(ctx context.Context) (*Anchor, error) {
	var a *Anchor
	err := b.execute(ctx, "anchor", nil, &a)
	return a, err
}
func (b *Backend) Place(ctx context.Context, f Frame) error   { return b.execute(ctx, "place", f, nil) }
func (b *Backend) Glass(ctx context.Context, r float64) error { return b.execute(ctx, "glass", r, nil) }
func (b *Backend) ShowPanel(ctx context.Context) error        { return b.execute(ctx, "show", nil, nil) }
func (b *Backend) HidePanel(ctx context.Context) error        { return b.execute(ctx, "hide", nil, nil) }

// The callback runs only on AppKit, with current local-URL and host-generation
// checks. Handles are borrowed for this callback and must never escape to JS.
func (b *Backend) WithNativeState(ctx context.Context, fn func(nativebridge.NativeView) error) error {
	if err := b.ready(ctx); err != nil {
		return err
	}
	if fn == nil || b.options.CheckPanelLease == nil {
		return bridge.ErrUnavailable
	}
	p, ok := b.platform.(interface {
		observe(context.Context, func(nativebridge.NativeView) error) error
	})
	if !ok {
		return nativebridge.ErrPlatform
	}
	return p.observe(ctx, fn)
}
func (b *Backend) Close(ctx context.Context) error {
	if b.closed.Load() {
		return nil
	}
	if err := b.platform.close(ctx); err != nil {
		return err
	}
	b.closed.Store(true)
	if !b.panel.Load() {
		return nil
	}
	live, err := b.options.Factory.Windows(ctx)
	if err != nil {
		return err
	}
	for _, v := range live {
		if v.Label == Label {
			return b.options.Factory.Close(ctx, Label)
		}
	}
	return nil
}
