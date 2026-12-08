package windows

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

type testNative struct {
	live       []Window
	monitors   []Monitor
	created    []Frame
	closed     []string
	applied    []Frame
	failCreate bool
	quits      int
}

func (n *testNative) Windows(context.Context) ([]Window, error) {
	return append([]Window(nil), n.live...), nil
}
func (n *testNative) Monitors(context.Context) ([]Monitor, error) { return n.monitors, nil }
func (n *testNative) Create(_ context.Context, f Frame) error {
	n.created = append(n.created, f)
	if n.failCreate {
		return errors.New("real native creation failed")
	}
	n.live = append(n.live, Window{Frame: f})
	return nil
}
func (n *testNative) Apply(_ context.Context, f Frame) error {
	n.applied = append(n.applied, f)
	for i := range n.live {
		if n.live[i].Label == f.Label {
			n.live[i].Frame = f
		}
	}
	return nil
}
func (n *testNative) Close(_ context.Context, label string) error {
	n.closed = append(n.closed, label)
	for i, w := range n.live {
		if w.Label == label {
			n.live = append(n.live[:i], n.live[i+1:]...)
			break
		}
	}
	return nil
}
func (n *testNative) Quit(context.Context) error { n.quits++; return nil }
func TestRestoreUsesPersistedNativeFramesAndDropsFailedSecondary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	saved := Registry{NextID: 8, Windows: []Frame{{Label: "main", X: 5000, Y: 100, W: 1280, H: 800}, {Label: "w7", X: 10, Y: 20, W: 1000, H: 700}}}
	if err := Save(path, saved); err != nil {
		t.Fatal(err)
	}
	native := &testNative{live: []Window{{Frame: Frame{Label: "main", W: 1280, H: 800}}}, monitors: []Monitor{{W: 2560, H: 1440}}, failCreate: true}
	controller := New(path, native, nil, nil)
	if err := controller.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(native.created) != 1 || native.created[0].Label != "w7" || len(native.applied) != 1 || native.applied[0].X != 640 {
		t.Fatalf("actual operations %#v %#v", native.created, native.applied)
	}
	if got := Load(path); got.NextID != 8 || len(got.Windows) != 1 || got.Windows[0].Label != "main" {
		t.Fatal(got)
	}
}
func TestNewWindowConsumesFailedIDAndCascadesActualFocusedHost(t *testing.T) {
	native := &testNative{live: []Window{{Frame: Frame{Label: "main", X: 0, Y: 0, W: 1280, H: 800}}, {Frame: Frame{Label: "w9", X: 100, Y: 200, W: 1200, H: 700, Fullscreen: true}, Focused: true}}, monitors: []Monitor{{W: 2560, H: 1440}}}
	controller := New(filepath.Join(t.TempDir(), "windows.json"), native, nil, nil)
	if err := controller.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	native.failCreate = true
	if _, err := controller.NewWindow(context.Background()); err == nil {
		t.Fatal("fake native success")
	}
	native.failCreate = false
	frame, err := controller.NewWindow(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if frame.Label != "w3" || frame.X != 124 || frame.Y != 224 || frame.Fullscreen {
		t.Fatal(frame)
	}
	labels, err := controller.WindowsRegistry(context.Background())
	if err != nil || !reflect.DeepEqual(labels, []string{"main", "w3"}) {
		t.Fatalf("registry advertises absent objects: %v %v", labels, err)
	}
}
func TestCloseNonLastForgetsButLastAndQuitPreservePaneOriginalFrame(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	native := &testNative{live: []Window{{Frame: Frame{Label: "main", X: 1, Y: 2, W: 640, H: 800}}, {Frame: Frame{Label: "w2", X: 20, Y: 30, W: 1000, H: 700}}, {Frame: Frame{Label: "otto-tray"}}}}
	original := Frame{Label: "main", X: 1, Y: 2, W: 1280, H: 800}
	marked := false
	controller := New(path, native, func(label string) (Frame, bool) { return original, label == "main" }, func() { marked = true })
	if err := controller.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := controller.CloseRequested(context.Background(), "w2"); err != nil {
		t.Fatal(err)
	}
	if native.quits != 0 || !reflect.DeepEqual(native.closed, []string{"w2"}) {
		t.Fatal(native)
	}
	if err := controller.CloseRequested(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	if !marked || !controller.Quitting() || native.quits != 1 {
		t.Fatal("last host did not quit")
	}
	got := Load(path)
	if len(got.Windows) != 1 || got.Windows[0] != original {
		t.Fatalf("quit persisted squeezed pane host: %#v", got)
	}
	if err := controller.CloseRequested(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	if native.quits != 1 {
		t.Fatal("quitting close forgot/requit")
	}
}
func TestHostedRoomKeepsAppAliveWithoutRegistryOrMenuMembership(t *testing.T) {
	native := &testNative{live: []Window{{Frame: Frame{Label: "main", W: 1280, H: 800}}, {Frame: Frame{Label: "host-room-1"}}}}
	controller := New(filepath.Join(t.TempDir(), "windows.json"), native, nil, nil)
	if err := controller.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := controller.CloseRequested(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	if native.quits != 0 {
		t.Fatal("live host room prematurely killed")
	}
	if err := controller.CloseRequested(context.Background(), "host-room-1"); err != nil {
		t.Fatal(err)
	}
	if native.quits != 1 {
		t.Fatal("last host room did not quit")
	}
}

func TestExternalQuitPreparationSnapshotsFullSetBeforeProviderCleanup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	native := &testNative{live: []Window{{Frame: Frame{Label: "main", W: 1280, H: 800}}, {Frame: Frame{Label: "w2", W: 1200, H: 700}}}}
	marked := false
	controller := New(path, native, nil, func() { marked = true })
	if err := controller.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := controller.PrepareQuit(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := Load(path)
	if !marked || !controller.Quitting() || native.quits != 0 || len(got.Windows) != 2 {
		t.Fatalf("premature exit or incomplete quit snapshot: %#v native=%#v", got, native)
	}
	native.live = nil
	if err := controller.PrepareQuit(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotAgain := Load(path); !reflect.DeepEqual(gotAgain, got) {
		t.Fatal("provider teardown overwrote quit frames", gotAgain)
	}
}
