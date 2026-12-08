package rooms

import (
	"context"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
)

type Factory interface {
	Windows(context.Context) ([]windows.Window, error)
	CreateView(context.Context, windows.ViewSpec) error
	Focus(context.Context, string) error
}
type CallerResolver interface {
	WithNativeCaller(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error
}
type Backend struct {
	factory  Factory
	resolver CallerResolver
}

func NewNative(factory Factory, resolver CallerResolver) (*Backend, error) {
	if factory == nil || resolver == nil {
		return nil, bridge.ErrUnavailable
	}
	if !nativeURLSupported() {
		return nil, nativebridge.ErrPlatform
	}
	return &Backend{factory: factory, resolver: resolver}, nil
}
func (b *Backend) WithCaller(ctx context.Context, caller bridge.Caller, fn func(string) error) error {
	return b.resolver.WithNativeCaller(ctx, caller, func(view nativebridge.NativeView) error {
		url, err := nativeURL(view)
		if err != nil {
			return err
		}
		return fn(url)
	})
}
func (b *Backend) Windows(ctx context.Context) ([]windows.Window, error) {
	return b.factory.Windows(ctx)
}
func (b *Backend) CreateView(ctx context.Context, spec windows.ViewSpec) error {
	return b.factory.CreateView(ctx, spec)
}
func (b *Backend) Focus(ctx context.Context, label string) error { return b.factory.Focus(ctx, label) }
