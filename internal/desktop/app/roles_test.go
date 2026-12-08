package app

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
)

// Recording hooks prove Go composition ordering only. The coordinator's
// actual Wails fixture remains the native object/bridge/delegate proof.
func TestRoleAttachBindsPanesOnlyForRegistryHostsAndRollsBackFailure(t *testing.T) {
	for _, label := range []string{"main", "w2", "popout-1", "host-room-1", "otto-tray", "otto-bar"} {
		t.Run(label, func(t *testing.T) {
			var effects []string
			r := &roleLifecycle{hooks: roleHooks{
				attach: func(label string, _ nativebridge.NativeView) error {
					effects = append(effects, "attach:"+label)
					return nil
				},
				bindPane: func(label string, _ nativebridge.NativeView) error {
					effects = append(effects, "pane:"+label)
					return nil
				},
			}}
			if err := r.attach(label, nativebridge.NativeView{}); err != nil {
				t.Fatal(err)
			}
			want := []string{"attach:" + label}
			if windows.IsRegistry(label) {
				want = append(want, "pane:"+label)
			}
			if !reflect.DeepEqual(effects, want) {
				t.Fatalf("native role %s effects %v want%v", label, effects, want)
			}
		})
	}
	var effects []string
	failure := errors.New("native pane binding failed")
	r := &roleLifecycle{hooks: roleHooks{
		attach:   func(label string, _ nativebridge.NativeView) error { effects = append(effects, "attach"); return nil },
		bindPane: func(label string, _ nativebridge.NativeView) error { effects = append(effects, "pane"); return failure },
		revoke:   func(string) error { effects = append(effects, "revoke"); return nil },
	}}
	if err := r.attach("main", nativebridge.NativeView{}); !errors.Is(err, failure) || !reflect.DeepEqual(effects, []string{"attach", "pane", "revoke"}) {
		t.Fatalf("failed native bind leaked attachment: %v %v", err, effects)
	}
	effects = nil
	if err := r.attach("room-1", nativebridge.NativeView{}); !errors.Is(err, bridge.ErrUnauthorized) || len(effects) != 0 {
		t.Fatal("unprivileged invitation passed through local attachment")
	}
	r.hooks.attach = func(string, nativebridge.NativeView) error { return failure }
	if err := r.attach("main", nativebridge.NativeView{}); !errors.Is(err, failure) || len(effects) != 0 {
		t.Fatal("failed actual attachment projected pane host")
	}
}

func TestRoleCloseGeometryAndDestructionMatchSourceOrder(t *testing.T) {
	ctx := context.Background()
	var effects []string
	r := &roleLifecycle{hooks: roleHooks{
		popoutClose: func(_ context.Context, label string) { effects = append(effects, "popout-close:"+label) },
		windowClose: func(_ context.Context, label string) error {
			effects = append(effects, "window-close:"+label)
			return nil
		},
		popoutGeometry:  func(_ context.Context, label string) { effects = append(effects, "popout-frame:"+label) },
		windowGeometry:  func(context.Context) { effects = append(effects, "registry-frame") },
		popoutDestroyed: func(label string) { effects = append(effects, "popout-destroy:"+label) },
		roomDestroyed:   func(label string) { effects = append(effects, "room-destroy:"+label) },
		revoke:          func(label string) error { effects = append(effects, "revoke:"+label); return nil },
	}}
	if err := r.closeRequested(ctx, "popout-1"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(effects, []string{"popout-close:popout-1", "window-close:popout-1"}) {
		t.Fatalf("last-window bookkeeping ran before final popout frame: %v", effects)
	}
	effects = nil
	if err := r.closeRequested(ctx, "host-room-1"); err != nil || !reflect.DeepEqual(effects, []string{"window-close:host-room-1"}) {
		t.Fatalf("hosted keepalive close %v %v", err, effects)
	}
	effects = nil
	for _, label := range []string{"popout-1", "main", "w2", "host-room-1", "otto-tray", "otto-bar", "room-1"} {
		r.geometry(ctx, label)
	}
	if !reflect.DeepEqual(effects, []string{"popout-frame:popout-1", "registry-frame", "registry-frame"}) {
		t.Fatalf("wrong persistence store/role: %v", effects)
	}
	effects = nil
	if err := r.destroyed("host-room-1"); err != nil {
		t.Fatal(err)
	}
	if err := r.destroyed("popout-1"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(effects, []string{"room-destroy:host-room-1", "revoke:host-room-1", "popout-destroy:popout-1", "revoke:popout-1"}) {
		t.Fatalf("native context outlived lease destruction: %v", effects)
	}
}

func TestFocusedRoleMenuIncludesPopoutAndPreservesPaneFallback(t *testing.T) {
	for _, tc := range []struct {
		focused, pane, want string
		paneCalls           int
	}{
		{"popout-1", "", "popout-1", 0}, {"main", "otto-pane-main", "otto-pane-main", 1},
		{"w2", "w2", "w2", 1}, {"host-room-1", "", "", 0}, {"otto-tray", "", "", 0}, {"otto-bar", "", "", 0},
		{"", "otto-pane-window-main", "otto-pane-window-main", 1}, {"", "", "", 1},
	} {
		t.Run(tc.focused+tc.pane, func(t *testing.T) {
			var live []windows.Window
			if tc.focused != "" {
				live = []windows.Window{{Frame: windows.Frame{Label: tc.focused}, Focused: true}}
			}
			calls := 0
			got, err := focusedRoleMenu(context.Background(), live, func(context.Context) (string, error) { calls++; return tc.pane, nil })
			if err != nil || got != tc.want || calls != tc.paneCalls {
				t.Fatalf("route got%q err%v paneCalls%d want%q/%d", got, err, calls, tc.want, tc.paneCalls)
			}
		})
	}
}

func TestRoleCleanupSnapshotsBeforeClosingAndPreservesErrors(t *testing.T) {
	var effects []string
	first, last := errors.New("snapshot failed"), errors.New("host close failed")
	cleanup := roleCleanupHooks{
		prepare:      func(context.Context) error { effects = append(effects, "prepare-original-pane-frame"); return first },
		stopPopouts:  func() { effects = append(effects, "stop-popouts") },
		stopTray:     func() { effects = append(effects, "stop-tray") },
		closeRooms:   func() { effects = append(effects, "clear-rooms") },
		closeTray:    func(context.Context) error { effects = append(effects, "close-tray"); return nil },
		closePanes:   func(context.Context) error { effects = append(effects, "close-panes"); return nil },
		closeWindows: func(context.Context) error { effects = append(effects, "close-windows"); return nil },
		closeBridge:  func(context.Context) error { effects = append(effects, "close-bridge"); return last },
	}
	err := cleanupRoles(context.Background(), cleanup)
	want := []string{"prepare-original-pane-frame", "stop-popouts", "stop-tray", "clear-rooms", "close-tray", "close-panes", "close-windows", "close-bridge"}
	if !reflect.DeepEqual(effects, want) || !errors.Is(err, first) || !errors.Is(err, last) {
		t.Fatalf("cleanup order/errors %v %v", effects, err)
	}
}

func TestRoleCleanupStopsBarBeforeClosingNativePanels(t *testing.T) {
	var effects []string
	barFailure := errors.New("bar native close failed")
	hooks := roleCleanupHooks{
		prepare:      func(context.Context) error { effects = append(effects, "prepare"); return nil },
		stopBar:      func() { effects = append(effects, "stop-bar") },
		stopTray:     func() { effects = append(effects, "stop-tray") },
		closeBar:     func(context.Context) error { effects = append(effects, "close-bar"); return barFailure },
		closeTray:    func(context.Context) error { effects = append(effects, "close-tray"); return nil },
		closePanes:   func(context.Context) error { effects = append(effects, "close-panes"); return nil },
		closeWindows: func(context.Context) error { effects = append(effects, "close-windows"); return nil },
		closeBridge:  func(context.Context) error { effects = append(effects, "close-bridge"); return nil },
	}
	err := cleanupRoles(context.Background(), hooks)
	want := []string{"prepare", "stop-bar", "stop-tray", "close-bar", "close-tray", "close-panes", "close-windows", "close-bridge"}
	if !reflect.DeepEqual(effects, want) || !errors.Is(err, barFailure) {
		t.Fatal(effects, err)
	}
}
