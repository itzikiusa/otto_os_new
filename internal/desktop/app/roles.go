package app

import (
	"context"
	"errors"
	"strings"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
)

// Hooks join concrete providers at the native shell boundary. These labels and
// handles are supplied by the owned factory, never by page metadata or queries.
type roleHooks struct {
	attach          func(string, nativebridge.NativeView) error
	bindPane        func(string, nativebridge.NativeView) error
	revoke          func(string) error
	popoutClose     func(context.Context, string)
	windowClose     func(context.Context, string) error
	popoutGeometry  func(context.Context, string)
	windowGeometry  func(context.Context)
	popoutDestroyed func(string)
	roomDestroyed   func(string)
}
type roleLifecycle struct{ hooks roleHooks }

func (r *roleLifecycle) attach(label string, view nativebridge.NativeView) error {
	if strings.HasPrefix(label, "room-") {
		return bridge.ErrUnauthorized
	}
	if r.hooks.attach == nil {
		return bridge.ErrUnavailable
	}
	if err := r.hooks.attach(label, view); err != nil {
		return err
	}
	if !windows.IsRegistry(label) {
		return nil
	}
	var err error
	if r.hooks.bindPane == nil {
		err = bridge.ErrUnavailable
	} else {
		err = r.hooks.bindPane(label, view)
	}
	if err != nil {
		if r.hooks.revoke != nil {
			return errors.Join(err, r.hooks.revoke(label))
		}
		return err
	}
	return nil
}

// The pane delegate has already had the opportunity to prevent a close before
// the factory dispatches this callback. Do not intercept a second time here.
func (r *roleLifecycle) closeRequested(ctx context.Context, label string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.HasPrefix(label, "popout-") {
		if r.hooks.popoutClose == nil {
			return bridge.ErrUnavailable
		}
		r.hooks.popoutClose(ctx, label)
	}
	if r.hooks.windowClose == nil {
		return bridge.ErrUnavailable
	}
	return r.hooks.windowClose(ctx, label)
}
func (r *roleLifecycle) geometry(ctx context.Context, label string) {
	if ctx.Err() != nil {
		return
	}
	if strings.HasPrefix(label, "popout-") {
		if r.hooks.popoutGeometry != nil {
			r.hooks.popoutGeometry(ctx, label)
		}
	} else if windows.IsApp(label) && r.hooks.windowGeometry != nil {
		r.hooks.windowGeometry(ctx)
	}
}
func (r *roleLifecycle) destroyed(label string) error {
	if strings.HasPrefix(label, "host-room-") && r.hooks.roomDestroyed != nil {
		r.hooks.roomDestroyed(label)
	}
	if strings.HasPrefix(label, "popout-") && r.hooks.popoutDestroyed != nil {
		r.hooks.popoutDestroyed(label)
	}
	if r.hooks.revoke != nil {
		return r.hooks.revoke(label)
	}
	return nil // An unprivileged invitation never had a native bridge target.
}

// A focused registry host retains the original pane-aware native resolution;
// a popout resolves from actual factory focus without requiring pane binding.
// Companion windows are pane-owned rather than factory-owned and use fallback.
func focusedRoleMenu(ctx context.Context, live []windows.Window, pane func(context.Context) (string, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	for _, window := range live {
		if !window.Focused {
			continue
		}
		if !windows.IsApp(window.Label) {
			return windows.PrimaryLabel(live), nil
		}
		if !windows.IsRegistry(window.Label) || pane == nil {
			return window.Label, nil
		}
		focused, err := pane(ctx)
		if err != nil {
			return "", err
		}
		if focused != "" {
			return focused, nil
		}
		return window.Label, nil
	}
	if pane == nil {
		return windows.PrimaryLabel(live), nil
	}
	focused, err := pane(ctx)
	if err != nil {
		return "", err
	}
	if focused != "" && (windows.IsApp(focused) || strings.HasPrefix(focused, "otto-pane-")) {
		return focused, nil
	}
	return windows.PrimaryLabel(live), nil
}

type roleCleanupHooks struct {
	prepare                                                    func(context.Context) error
	stopPopouts, stopBar, stopTray, closeRooms                 func()
	closeBar, closeTray, closePanes, closeWindows, closeBridge func(context.Context) error
	closeBackground                                            func(context.Context) error
}

// The shell's existing once-only owner calls this ordered resource cleanup.
// Optional hooks represent resources not constructed after a setup failure.
func cleanupRoles(ctx context.Context, hooks roleCleanupHooks) error {
	var failures []error
	// Native publication must be joined while the original primary view and
	// AppKit dispatcher still exist. Failure retains every downstream owner.
	if hooks.closeBackground != nil {
		if err := hooks.closeBackground(ctx); err != nil {
			return err
		}
	}
	if hooks.prepare != nil {
		failures = append(failures, hooks.prepare(ctx))
	}
	if hooks.stopPopouts != nil {
		hooks.stopPopouts()
	}
	if hooks.stopBar != nil {
		hooks.stopBar()
	}
	if hooks.stopTray != nil {
		hooks.stopTray()
	}
	if hooks.closeRooms != nil {
		hooks.closeRooms()
	}
	for _, close := range []func(context.Context) error{hooks.closeBar, hooks.closeTray, hooks.closePanes, hooks.closeWindows, hooks.closeBridge} {
		if close != nil {
			failures = append(failures, close(ctx))
		}
	}
	return errors.Join(failures...)
}
