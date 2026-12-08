package snip

import (
	"context"
	"errors"
	"otto/internal/desktop/bridge"
	"strings"
	"testing"
)

type shortcutRegistry struct {
	ids   []string
	accel string
	err   error
}

func (r *shortcutRegistry) AccelFor(_ context.Context, id string) (string, error) {
	r.ids = append(r.ids, id)
	return r.accel, r.err
}
func (r *shortcutRegistry) Set(_ context.Context, id, accel string) error {
	r.ids = append(r.ids, id)
	if r.err == nil {
		r.accel = accel
	}
	return r.err
}

type editorWindows struct {
	ids []string
	err error
}

func (w *editorWindows) CreateSnipWindow(_ context.Context, id string) error {
	w.ids = append(w.ids, id)
	return w.err
}
func TestSnipAliasesUseOneRegistryAndPreserveErrors(t *testing.T) {
	registry := &shortcutRegistry{accel: "Cmd+Ctrl+Shift+2"}
	s := New(registry, nil)
	ctx := context.Background()
	got, err := s.SnipGetShortcut(ctx)
	if err != nil || got != registry.accel {
		t.Fatal(got, err)
	}
	if err = s.SnipSetShortcut(ctx, "Alt+F15"); err != nil || registry.accel != "Alt+F15" {
		t.Fatal(err, registry)
	}
	if len(registry.ids) != 2 || registry.ids[0] != "snip" || registry.ids[1] != "snip" {
		t.Fatal(registry.ids)
	}
	registry.err = errors.New("native registration rejected")
	if err = s.SnipSetShortcut(ctx, "Alt+F16"); !errors.Is(err, registry.err) || registry.accel != "Alt+F15" {
		t.Fatal(err, registry.accel)
	}
}
func TestSnipSourceIDGuardBeforeWindowEffects(t *testing.T) {
	w := &editorWindows{}
	s := New(nil, w)
	ctx := context.Background()
	for _, id := range []string{"", "1234567", strings.Repeat("a", 65), "../../etc", "abc'); alert(1);//", "longunicodeé123", "abc_defgh", "abc-defgh"} {
		if err := s.OpenSnipWindow(ctx, id); err == nil || err.Error() != "invalid snip id" || len(w.ids) != 0 {
			t.Fatal(id, err, w.ids)
		}
	}
	for _, id := range []string{"01234567", "01J8ZX0N7Q2R4T6V8X0Z2B4D6F", strings.Repeat("Z", 64)} {
		if err := s.OpenSnipWindow(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if len(w.ids) != 3 {
		t.Fatal(w.ids)
	}
	w.err = errors.New("could not create snip window: native window creation failed")
	if err := s.OpenSnipWindow(ctx, "01234567"); !errors.Is(err, w.err) {
		t.Fatal(err)
	}
}
func TestUnimplementedNativeWindowNeverReportsSuccessAndClosedSkipsEffects(t *testing.T) {
	ctx := context.Background()
	s := New(nil, nil)
	if err := s.OpenSnipWindow(ctx, "01234567"); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := s.SnipGetShortcut(ctx); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatal(err)
	}
	r := &shortcutRegistry{}
	w := &editorWindows{}
	s = New(r, w)
	s.Close()
	if err := s.OpenSnipWindow(ctx, "01234567"); !errors.Is(err, bridge.ErrUnavailable) || len(w.ids) != 0 {
		t.Fatal(err, w.ids)
	}
	if err := s.SnipSetShortcut(ctx, "Alt+F17"); !errors.Is(err, bridge.ErrUnavailable) || len(r.ids) != 0 {
		t.Fatal(err, r.ids)
	}
}
