package browser

import (
	"context"
	"encoding/json"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"sync"
	"sync/atomic"
)

type CallerResolver interface {
	WithNativeCaller(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error
}
type Events interface {
	BrowserURL(context.Context, string, string, string) error
	BrowserNewTab(context.Context, string, string) error
}
type NativeOptions struct {
	Resolver CallerResolver
	Events   Events
}
type nativePlatform interface {
	execute(context.Context, nativebridge.NativeView, string, Command) (json.RawMessage, error)
	evaluate(context.Context, nativebridge.NativeView, string, string, string) (PendingEval, error)
	observe(context.Context, nativebridge.NativeView, string, string, func(nativebridge.NativeView) error) error
	close(context.Context) error
}
type Backend struct {
	options        NativeOptions
	platform       nativePlatform
	closed         atomic.Bool
	closeMu        sync.Mutex
	cleaned        bool
	presentationMu sync.Mutex
	presentations  map[presentationKey]*presentationRecord
	surfaces       surfaceRuntime
}

var _ Native = (*Backend)(nil)

func NewNative(options NativeOptions) (*Backend, error) {
	if options.Resolver == nil || options.Events == nil {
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
func (b *Backend) withCaller(ctx context.Context, c bridge.Caller, fn func(nativebridge.NativeView, string) error) error {
	if err := b.ready(ctx); err != nil {
		return err
	}
	if b.options.Resolver == nil || b.platform == nil {
		return bridge.ErrUnavailable
	}
	return b.options.Resolver.WithNativeCaller(ctx, c, func(view nativebridge.NativeView) error {
		if err := b.ready(ctx); err != nil {
			return err
		}
		owner, err := c.CurrentWindowLabel()
		if err != nil {
			return err
		}
		return fn(view, owner)
	})
}
func (b *Backend) Has(ctx context.Context, c bridge.Caller, id string) (bool, error) {
	var exists bool
	err := b.withCaller(ctx, c, func(view nativebridge.NativeView, owner string) error {
		raw, err := b.platform.execute(ctx, view, owner, Command{Operation: "has", ID: id})
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, &exists)
	})
	return exists, err
}
func (b *Backend) Execute(ctx context.Context, c bridge.Caller, command Command) error {
	return b.withCaller(ctx, c, func(view nativebridge.NativeView, owner string) error {
		_, err := b.platform.execute(ctx, view, owner, command)
		return err
	})
}
func (b *Backend) Evaluate(ctx context.Context, c bridge.Caller, id, js string) (PendingEval, error) {
	var pending PendingEval
	err := b.withCaller(ctx, c, func(view nativebridge.NativeView, owner string) error {
		var err error
		pending, err = b.platform.evaluate(ctx, view, owner, id, js)
		return err
	})
	return pending, err
}

// WithNativeTab lends the actual registered remote child on AppKit's main queue.
// The callback must not retain either pointer. It has the same current native
// caller lease check as commands; it is never registered with Wails Bind.
func (b *Backend) WithNativeTab(ctx context.Context, c bridge.Caller, id string, fn func(nativebridge.NativeView) error) error {
	if fn == nil {
		return bridge.ErrUnavailable
	}
	return b.withCaller(ctx, c, func(view nativebridge.NativeView, owner string) error {
		return b.platform.observe(ctx, view, owner, id, fn)
	})
}
func (b *Backend) Close(ctx context.Context) error {
	b.closed.Store(true)
	if err := b.drainSurfaces(ctx); err != nil {
		return err
	}
	b.presentationMu.Lock()
	b.presentations = nil
	b.presentationMu.Unlock()
	b.closeMu.Lock()
	defer b.closeMu.Unlock()
	if b.cleaned {
		return nil
	}
	if b.platform != nil {
		if err := b.platform.close(ctx); err != nil {
			return err
		}
	}
	b.cleaned = true
	return nil
}
