package windows

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/nativebridge"
)

type EventKind int

const (
	EventCloseRequested EventKind = iota
	EventGeometry
	EventDestroyed
	EventPrimaryClosed
)

type NativeOptions struct {
	Origin string
	// Created observes explicit borrowed handles before initial role navigation.
	// Invitations never pass through Attach or the privileged native bridge.
	Created   func(string, ViewRole, nativebridge.NativeView)
	Attach    func(string, nativebridge.NativeView) error
	Destroyed func(string)
	Event     func(string, EventKind)
	Quit      func(context.Context) error
}
type nativePlatform interface {
	bind(nativebridge.NativeView) error
	execute(context.Context, string, any) (json.RawMessage, error)
	close(context.Context) error
}
type Factory struct {
	options  NativeOptions
	platform nativePlatform
}

func NewNative(options NativeOptions) (*Factory, error) {
	if options.Origin == "" {
		options.Origin = "wails://wails"
	}
	if options.Origin != "wails://wails" {
		return nil, errors.New("window factory requires owned Wails asset origin")
	}
	factory := &Factory{options: options}
	platform, err := newNativePlatform(factory)
	if err != nil {
		return nil, err
	}
	factory.platform = platform
	return factory, nil
}

// BindPrimary receives explicit borrowed handles on the Wails main-thread hook.
// Secondary native views call Attach before their first asset navigation.
func (f *Factory) BindPrimary(view nativebridge.NativeView) error {
	if f.options.Attach == nil {
		return errors.New("secondary windows require actual native bridge registration")
	}
	return f.platform.bind(view)
}
func (f *Factory) Windows(ctx context.Context) ([]Window, error) {
	raw, err := f.platform.execute(ctx, "windows", nil)
	if err != nil {
		return nil, err
	}
	var result []Window
	err = json.Unmarshal(raw, &result)
	return result, err
}
func (f *Factory) Monitors(ctx context.Context) ([]Monitor, error) {
	raw, err := f.platform.execute(ctx, "monitors", nil)
	if err != nil {
		return nil, err
	}
	var result []Monitor
	err = json.Unmarshal(raw, &result)
	return result, err
}
func (f *Factory) Create(ctx context.Context, frame Frame) error {
	_, err := f.platform.execute(ctx, "create", frame)
	return err
}
func (f *Factory) Apply(ctx context.Context, frame Frame) error {
	_, err := f.platform.execute(ctx, "apply", frame)
	return err
}
func (f *Factory) Close(ctx context.Context, label string) error {
	_, err := f.platform.execute(ctx, "close-window", map[string]string{"label": label})
	return err
}
func (f *Factory) Quit(ctx context.Context) error {
	if f.options.Quit == nil {
		return errors.New("native application quit unavailable")
	}
	return f.options.Quit(ctx)
}
func (f *Factory) SetZoom(ctx context.Context, label string, factor float64) error {
	if factor < 0.6 {
		factor = 0.6
	} else if factor > 2.0 {
		factor = 2.0
	}
	_, err := f.platform.execute(ctx, "set-zoom", map[string]any{"label": label, "factor": factor})
	return err
}
func (f *Factory) Role(ctx context.Context, role string) error {
	_, err := f.platform.execute(ctx, "role", map[string]string{"role": role})
	return err
}
func (f *Factory) CloseBackend(ctx context.Context) error { return f.platform.close(ctx) }

func (f *Factory) RequestClose(ctx context.Context, label string) error {
	_, err := f.platform.execute(ctx, "request-close", map[string]string{"label": label})
	return err
}
