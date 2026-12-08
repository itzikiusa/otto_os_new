package app

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/popouts"
	"otto/internal/desktop/windows"
)

type sourcePopoutFixture struct {
	popouts.Native
	live    []windows.Window
	created []windows.ViewSpec
	failure error
}

func (n *sourcePopoutFixture) Windows(context.Context) ([]windows.Window, error) {
	return n.live, n.failure
}
func (n *sourcePopoutFixture) Monitors(context.Context) ([]windows.Monitor, error) {
	return []windows.Monitor{{W: 3000, H: 1800}}, nil
}
func (n *sourcePopoutFixture) CreateView(_ context.Context, spec windows.ViewSpec) error {
	n.created = append(n.created, spec)
	return nil
}
func (n *sourcePopoutFixture) Focus(context.Context, string) error { return nil }

func TestPopoutSourceCascadeUsesDetachedOriginalFocusedOrMainFrame(t *testing.T) {
	for _, focused := range []bool{true, false} {
		name, label := "main-fallback", "main"
		if focused {
			name, label = "focused-secondary", "w8"
		}
		t.Run(name, func(t *testing.T) {
			current := windows.Window{Frame: windows.Frame{Label: label, X: 1400, Y: 800, W: 600, H: 400}, Focused: focused}
			original := windows.Frame{Label: label, X: 200, Y: 100, W: 1500, H: 1000, Fullscreen: true}
			native := &sourcePopoutFixture{live: []windows.Window{current}}
			controller := windows.New(filepath.Join(t.TempDir(), "windows.json"), nil, func(candidate string) (windows.Frame, bool) { return original, candidate == label }, nil)
			defer controller.Stop()
			source := popoutFrameSource{Native: native, frame: controller.LiveFrame}
			live, err := source.Windows(context.Background())
			if err != nil || len(live) != 1 || live[0].Frame != original || live[0].Focused != focused {
				t.Fatal(live, err)
			}
			if !reflect.DeepEqual(native.live, []windows.Window{current}) {
				t.Fatal("source projection mutated actual native snapshot", native.live)
			}
			service := popouts.New(filepath.Join(t.TempDir(), "popouts.json"), source)
			defer service.Stop()
			label, err := service.OpenPopout(context.Background(), bridge.PopoutArgs{Route: "git/1"})
			if err != nil || label != "popout-1" || len(native.created) != 1 {
				t.Fatal(label, err, native.created)
			}
			want := windows.Frame{Label: label, X: 248, Y: 148, W: 1100, H: 760}
			if native.created[0].Frame == nil || *native.created[0].Frame != want {
				t.Fatalf("popout must use source original geometry: %#v want %#v", native.created[0].Frame, want)
			}
		})
	}
}
func TestPopoutFrameSourcePreservesUnavailableAndRawUnpairedFrames(t *testing.T) {
	current := windows.Window{Frame: windows.Frame{Label: "popout-9", X: 10, Y: 20, W: 900, H: 700}, Focused: true}
	native := &sourcePopoutFixture{live: []windows.Window{current}}
	controller := windows.New(filepath.Join(t.TempDir(), "windows.json"), nil, func(string) (windows.Frame, bool) { return windows.Frame{}, false }, nil)
	defer controller.Stop()
	source := popoutFrameSource{Native: native, frame: controller.LiveFrame}
	got, err := source.Windows(context.Background())
	if err != nil || !reflect.DeepEqual(got, native.live) {
		t.Fatal(got, err)
	}
	native.failure = errors.New("owned factory snapshot failed")
	got, err = source.Windows(context.Background())
	if got != nil || !errors.Is(err, native.failure) {
		t.Fatal(got, err)
	}
}
