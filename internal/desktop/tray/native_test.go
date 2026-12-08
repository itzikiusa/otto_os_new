package tray

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
)

type trayFactory struct {
	live    []windows.Window
	created []windows.ViewSpec
	closed  []string
	queries int
}

func (f *trayFactory) Windows(context.Context) ([]windows.Window, error) {
	f.queries++
	return f.live, nil
}
func (f *trayFactory) CreateView(_ context.Context, s windows.ViewSpec) error {
	f.created = append(f.created, s)
	f.live = append(f.live, windows.Window{Label: s.Label})
	return nil
}
func (f *trayFactory) Close(_ context.Context, label string) error {
	f.closed = append(f.closed, label)
	return nil
}

type trayPlatformRecorder struct {
	ops    []string
	args   []any
	closed bool
}

func (p *trayPlatformRecorder) execute(_ context.Context, op string, args any) (json.RawMessage, error) {
	p.ops = append(p.ops, op)
	p.args = append(p.args, args)
	if op == "has-tray" || op == "visible" {
		return json.RawMessage(`true`), nil
	}
	return json.RawMessage(`null`), nil
}
func (p *trayPlatformRecorder) bind(nativebridge.NativeView) error {
	p.ops = append(p.ops, "bind")
	return nil
}
func (p *trayPlatformRecorder) next(fn func())              { fn() }
func (p *trayPlatformRecorder) close(context.Context) error { p.closed = true; return nil }

type trayEventRecorder struct{ count int }

func (e *trayEventRecorder) TrayShown(context.Context) error { e.count++; return nil }

func TestNativeTrayRequiresRealFactoryAndEventSink(t *testing.T) {
	if b, err := NewNative(NativeOptions{}); b != nil || !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatalf("missing native dependencies %+v %v", b, err)
	}
}
func TestNativeTrayPanelCreationIsRoleSpecificAndIdempotent(t *testing.T) {
	f := &trayFactory{}
	p := &trayPlatformRecorder{}
	e := &trayEventRecorder{}
	b := &Backend{options: NativeOptions{Factory: f, Events: e}, platform: p}
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := b.EnsurePanel(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.created) != 1 {
		t.Fatalf("panel count %d", len(f.created))
	}
	spec := f.created[0]
	if spec.Role != windows.RoleTray || spec.Label != PopoverLabel || spec.URL != "wails://wails/index.html#/tray" || spec.Visible || spec.Width != 360 || spec.Height != 520 {
		t.Fatalf("wrong real panel spec %+v", spec)
	}
	if err := b.EmitShown(ctx); err != nil || e.count != 1 {
		t.Fatal("actual targeted shown sink omitted")
	}
	if err := b.Close(ctx); err != nil || !p.closed || !reflect.DeepEqual(f.closed, []string{PopoverLabel}) {
		t.Fatalf("native close %v %v %v", err, p.closed, f.closed)
	}
	if err := b.EnsurePanel(ctx); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatal("closed owner recreated panel")
	}
}
func TestNativeTrayBindingRejectsForeignLabelAndMissingHandles(t *testing.T) {
	b := &Backend{options: NativeOptions{Factory: &trayFactory{}, Events: &trayEventRecorder{}}, platform: &trayPlatformRecorder{}}
	if err := b.BindPanel("main", nativebridge.NativeView{}); err == nil {
		t.Fatal("foreign panel accepted")
	}
	if err := b.BindPanel(PopoverLabel, nativebridge.NativeView{}); err == nil {
		t.Fatal("nil panel handles accepted")
	}
}

func TestNativeTrayObservationRequiresLiveLeaseAndOwner(t *testing.T) {
	b := &Backend{options: NativeOptions{Factory: &trayFactory{}, Events: &trayEventRecorder{}}, platform: &trayPlatformRecorder{}}
	called := false
	if err := b.WithNativeState(context.Background(), func(NativeState) error { called = true; return nil }); !errors.Is(err, bridge.ErrUnavailable) || called {
		t.Fatalf("observation without bridge lease %v called=%v", err, called)
	}
	b.closed.Store(true)
	if err := b.WithNativeState(context.Background(), func(NativeState) error { called = true; return nil }); !errors.Is(err, bridge.ErrUnavailable) || called {
		t.Fatal("closed owner allowed borrowed observation")
	}
}

func TestUntouchedTrayOwnerCloseDoesNotQueryUnstartedFactory(t *testing.T) {
	factory := &trayFactory{}
	platform := &trayPlatformRecorder{}
	backend := &Backend{options: NativeOptions{Factory: factory, Events: &trayEventRecorder{}}, platform: platform}
	if err := backend.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !platform.closed || factory.queries != 0 || len(factory.closed) != 0 {
		t.Fatalf("untouched owner touched an unstarted native factory: closed=%v queries=%d windows=%v", platform.closed, factory.queries, factory.closed)
	}
}
