package windows

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

type snipNative struct {
	testNative
	snips      []string
	focused    []string
	focusError error
}

func (n *snipNative) CreateSnip(ctx context.Context, frame Frame, id string) error {
	n.snips = append(n.snips, id)
	return n.Create(ctx, frame)
}
func (n *snipNative) Focus(_ context.Context, label string) error {
	n.focused = append(n.focused, label)
	return n.focusError
}
func TestSnipUsesActualFocusedFrameCapsCascadesAndSharedRegistry(t *testing.T) {
	native := &snipNative{testNative: testNative{live: []Window{{Frame: Frame{Label: "main", W: 1280, H: 800}}, {Frame: Frame{Label: "w8", X: 200, Y: 100, W: 1500, H: 1000, Fullscreen: true}, Focused: true}}, monitors: []Monitor{{W: 3000, H: 1800}}}}
	path := filepath.Join(t.TempDir(), "windows.json")
	controller := New(path, native, nil, nil)
	if err := controller.CreateSnipWindow(context.Background(), "01234567"); err != nil {
		t.Fatal(err)
	}
	got := native.created[0]
	want := Frame{Label: "w2", X: 248, Y: 148, W: 1160, H: 820}
	if got != want || native.snips[0] != "01234567" || len(native.focused) != 1 || native.focused[0] != "w2" {
		t.Fatal(got, native.snips, native.focused)
	}
	saved := Load(path)
	if saved.NextID != 3 || len(saved.Windows) != 1 || saved.Windows[0] != want {
		t.Fatal(saved)
	}
	if _, err := controller.NewWindow(context.Background()); err != nil {
		t.Fatal(err)
	}
	if native.created[1].Label != "w3" {
		t.Fatal(native.created)
	}
}
func TestSnipFailedCreationConsumesLabelAndPreservesSourceError(t *testing.T) {
	n := &snipNative{testNative: testNative{failCreate: true}}
	c := New(filepath.Join(t.TempDir(), "windows.json"), n, nil, nil)
	ctx := context.Background()
	if err := c.CreateSnipWindow(ctx, "01234567"); err == nil || err.Error() != "could not create snip window: real native creation failed" {
		t.Fatal(err)
	}
	if len(n.focused) != 0 {
		t.Fatal(n.focused)
	}
	n.failCreate = false
	if err := c.CreateSnipWindow(ctx, "01234567"); err != nil {
		t.Fatal(err)
	}
	if n.created[0].Label != "w2" || n.created[1].Label != "w3" || n.created[1].X != 168 || n.created[1].Y != 168 || n.created[1].W != 1160 || n.created[1].H != 800 {
		t.Fatal(n.created)
	}
}
func TestSnipSourceFocusIsBestEffortAndInvalidIDsSkipNative(t *testing.T) {
	n := &snipNative{focusError: errors.New("native activation failed")}
	c := New(filepath.Join(t.TempDir(), "windows.json"), n, nil, nil)
	ctx := context.Background()
	if err := c.CreateSnipWindow(ctx, "bad/'route"); err == nil || err.Error() != "invalid snip id" || len(n.created) != 0 {
		t.Fatal(err, n.created)
	}
	if err := c.CreateSnipWindow(ctx, "01234567"); err != nil {
		t.Fatal("source ignores postbuild focus error", err)
	}
	c.Stop()
	if err := c.CreateSnipWindow(ctx, "01234567"); err == nil || len(n.created) != 1 {
		t.Fatal(err, n.created)
	}
}

// Pinned windows.rs create_snip_window selects live_frame for both the focused
// registry host and main fallback. live_frame first checks panes::original_frame,
// so a detached pane does not make newly captured editors inherit half a host.
func TestSnipCascadesSourceOriginalDetachedHostFrame(t *testing.T) {
	for _, focused := range []bool{true, false} {
		name := "main-fallback"
		label := "main"
		if focused {
			name = "focused-secondary"
			label = "w8"
		}
		t.Run(name, func(t *testing.T) {
			current := Frame{Label: label, X: 1400, Y: 800, W: 600, H: 400}
			saved := Frame{Label: label, X: 200, Y: 100, W: 1500, H: 1000, Fullscreen: true}
			native := &snipNative{testNative: testNative{live: []Window{{Frame: current, Focused: focused}}, monitors: []Monitor{{W: 3000, H: 1800}}}}
			path := filepath.Join(t.TempDir(), "windows.json")
			controller := New(path, native, func(candidate string) (Frame, bool) { return saved, candidate == label }, nil)
			defer controller.Stop()
			if err := controller.CreateSnipWindow(context.Background(), "01234567"); err != nil {
				t.Fatal(err)
			}
			want := Frame{Label: "w2", X: 248, Y: 148, W: 1160, H: 820}
			if len(native.created) != 1 || native.created[0] != want {
				t.Fatalf("snip must cascade saved source frame: got %#v want %#v", native.created, want)
			}
			if len(native.focused) != 1 || native.focused[0] != "w2" || len(native.snips) != 1 || native.snips[0] != "01234567" {
				t.Fatal(native.focused, native.snips)
			}
			registry := Load(path)
			if registry.NextID != 3 || len(registry.Windows) != 1 || registry.Windows[0] != want {
				t.Fatal(registry)
			}
		})
	}
}
