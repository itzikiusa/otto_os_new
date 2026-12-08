package popouts

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/windows"
)

type queuedContext struct {
	context.Context
	reached chan struct{}
	once    sync.Once
}

func (c *queuedContext) Done() <-chan struct{} { c.once.Do(func() { close(c.reached) }); return nil }

func TestStoppedServiceRejectsOpenAlreadyWaitingForNativeEffects(t *testing.T) {
	native := &nativeRecorder{}
	service := New(filepath.Join(t.TempDir(), "popouts.json"), native)
	service.action <- struct{}{} // An earlier native operation owns the queue.
	ctx := &queuedContext{Context: context.Background(), reached: make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, err := service.OpenPopout(ctx, bridge.PopoutArgs{Route: "home"}); done <- err }()
	<-ctx.reached // The open passed its initial stopped check and is queued.
	service.Stop()
	<-service.action
	select {
	case err := <-done:
		if err == nil || len(native.created) != 0 {
			t.Fatalf("stopped queued open caused native effects: err=%v created=%d", err, len(native.created))
		}
	case <-time.After(time.Second):
		t.Fatal("queued open did not finish")
	}
}

type nativeRecorder struct {
	live     []windows.Window
	monitors []windows.Monitor
	created  []windows.ViewSpec
	focused  []string
	hidden   []string
	routed   []string
	failure  error
}

func (n *nativeRecorder) Windows(context.Context) ([]windows.Window, error) {
	return append([]windows.Window(nil), n.live...), nil
}
func (n *nativeRecorder) Monitors(context.Context) ([]windows.Monitor, error) { return n.monitors, nil }
func (n *nativeRecorder) CreateView(_ context.Context, spec windows.ViewSpec) error {
	n.created = append(n.created, spec)
	if n.failure != nil {
		return n.failure
	}
	n.live = append(n.live, windows.Window{Frame: *spec.Frame})
	return nil
}
func (n *nativeRecorder) Focus(_ context.Context, label string) error {
	n.focused = append(n.focused, label)
	return nil
}
func (n *nativeRecorder) Hide(_ context.Context, label string) error {
	n.hidden = append(n.hidden, label)
	return nil
}
func (n *nativeRecorder) SetRoute(_ context.Context, label, route string) error {
	n.routed = append(n.routed, label+":"+route)
	return nil
}
func TestOpenPopoutCreatesActualSpecAndFocusesRouteSingleton(t *testing.T) {
	native := &nativeRecorder{live: []windows.Window{{Frame: windows.Frame{Label: "main", X: 10, Y: 20, W: 1200, H: 900}}, {Frame: windows.Frame{Label: "w2", X: 100, Y: 80, W: 900, H: 700}, Focused: true}}, monitors: []windows.Monitor{{W: 2560, H: 1600}}}
	service := New(filepath.Join(t.TempDir(), "popouts.json"), native)
	defer service.Stop()
	title := "DB\n— orders"
	label, err := service.OpenPopout(context.Background(), bridge.PopoutArgs{Route: "#/git/1", Title: &title})
	if err != nil || label != "popout-1" {
		t.Fatalf("open %q %v", label, err)
	}
	spec := native.created[0]
	want := windows.Frame{Label: label, X: 148, Y: 128, W: 900, H: 700}
	if spec.Frame == nil || *spec.Frame != want || spec.URL != "wails://wails/index.html?popout=1#/git/1" || spec.Title != "DB— orders" || spec.Role != windows.RolePopout {
		t.Fatalf("source spec %+v frame%+v", spec, spec.Frame)
	}
	repeated, err := service.OpenPopout(context.Background(), bridge.PopoutArgs{Route: " /git/1 "})
	if err != nil || repeated != label || len(native.created) != 1 || !reflect.DeepEqual(native.focused, []string{label, label}) {
		t.Fatalf("route singleton %q %v %+v", repeated, err, native)
	}
}
func TestCreationFailureConsumesLabelAndDoesNotLeaveRouteSingleton(t *testing.T) {
	native := &nativeRecorder{failure: errors.New("AppKit create failed")}
	service := New(filepath.Join(t.TempDir(), "popouts.json"), native)
	defer service.Stop()
	_, err := service.OpenPopout(context.Background(), bridge.PopoutArgs{Route: "home"})
	if err == nil || err.Error() != "could not open window: AppKit create failed" {
		t.Fatalf("native error %v", err)
	}
	native.failure = nil
	label, err := service.OpenPopout(context.Background(), bridge.PopoutArgs{Route: "home"})
	if err != nil || label != "popout-2" || len(native.created) != 2 {
		t.Fatalf("failed label reused: %q %v", label, err)
	}
}
func TestOpenInOttoUsesSourcePrimaryAndValidatesBeforeEffects(t *testing.T) {
	native := &nativeRecorder{live: []windows.Window{{Frame: windows.Frame{Label: "popout-1"}, Focused: true}, {Frame: windows.Frame{Label: "main"}}, {Frame: windows.Frame{Label: "w2"}}}}
	service := New(filepath.Join(t.TempDir(), "popouts.json"), native)
	defer service.Stop()
	route := "#/settings/appearance"
	if err := service.OpenInOtto(context.Background(), bridge.OpenInOttoArgs{Route: &route}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(native.hidden, []string{"otto-bar", "otto-tray"}) || !reflect.DeepEqual(native.focused, []string{"main"}) || !reflect.DeepEqual(native.routed, []string{"main:settings/appearance"}) {
		t.Fatalf("source primary/hide routing %+v", native)
	}
	native.hidden = nil
	native.focused = nil
	native.routed = nil
	bad := "a\x00b"
	if err := service.OpenInOtto(context.Background(), bridge.OpenInOttoArgs{Route: &bad}); err == nil || err.Error() != `route "a\0b" is not navigable` {
		t.Fatalf("source debug error %v", err)
	}
	if len(native.hidden) != 0 || len(native.focused) != 0 || len(native.routed) != 0 {
		t.Fatal("invalid route caused native effects")
	}
	native.live = []windows.Window{{Frame: windows.Frame{Label: "w2"}}, {Frame: windows.Frame{Label: "popout-1"}, Focused: true}}
	if err := service.OpenInOtto(context.Background(), bridge.OpenInOttoArgs{}); err != nil {
		t.Fatal(err)
	}
	if native.focused[0] != "popout-1" {
		t.Fatal("source focused app fallback lost")
	}
	native.live = []windows.Window{{Frame: windows.Frame{Label: "otto-tray"}}, {Frame: windows.Frame{Label: "host-room-1"}}}
	if err := service.OpenInOtto(context.Background(), bridge.OpenInOttoArgs{}); err == nil || err.Error() != "no Otto window to open" {
		t.Fatalf("non-app selected as source primary: %v", err)
	}
}
func TestCloseRemembersFinalFrameSkipsFullscreenAndReopensWithFreshLabel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "popouts.json")
	native := &nativeRecorder{}
	service := New(path, native)
	defer service.Stop()
	label, err := service.OpenPopout(context.Background(), bridge.PopoutArgs{Route: "home"})
	if err != nil {
		t.Fatal(err)
	}
	native.live[0].Frame = windows.Frame{Label: label, X: 42, Y: 73, W: 880, H: 660}
	service.CloseRequested(context.Background(), label)
	native.live = nil
	saved := loadStore(path).Frames["home"]
	if saved.X != 42 || saved.Y != 73 || saved.W != 880 {
		t.Fatalf("final source frame missing: %+v", saved)
	}
	label, err = service.OpenPopout(context.Background(), bridge.PopoutArgs{Route: "home"})
	if err != nil || label != "popout-2" {
		t.Fatalf("new label %s %v", label, err)
	}
	if got := native.created[1].Frame; got.X != 42 || got.Y != 73 || got.W != 880 || got.Label != label {
		t.Fatalf("remembered route frame %+v", got)
	}
	native.live[0].Fullscreen = true
	native.live[0].X = 999
	service.CloseRequested(context.Background(), label)
	if got := loadStore(path).Frames["home"]; got.X != 42 {
		t.Fatal("fullscreen frame overwrote source normal frame")
	}
}

func TestSourceDebounceIsGlobalAndStoppedWorkDoesNotPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "popouts.json")
	native := &nativeRecorder{}
	service := New(path, native)
	defer service.Stop()
	first, err := service.OpenPopout(context.Background(), bridge.PopoutArgs{Route: "home"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.OpenPopout(context.Background(), bridge.PopoutArgs{Route: "git/1"})
	if err != nil {
		t.Fatal(err)
	}
	service.ScheduleSave(context.Background(), first)
	service.ScheduleSave(context.Background(), second)
	time.Sleep(500 * time.Millisecond)
	got := loadStore(path)
	if len(got.Frames) != 1 || got.Frames["git/1"].Label != second {
		t.Fatalf("source global debounce saved wrong routes: %+v", got)
	}
	service.ScheduleSave(context.Background(), first)
	service.Stop()
	time.Sleep(450 * time.Millisecond)
	if got := loadStore(path); len(got.Frames) != 1 {
		t.Fatal("stopped timer persisted native frames")
	}
}
