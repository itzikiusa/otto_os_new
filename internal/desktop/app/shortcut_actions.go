package app

import (
	"context"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/shortcuts"
	"otto/internal/desktop/windows"
	"strings"
)

type shortcutBar interface {
	BarToggle(context.Context) error
	Voice(context.Context, bool) error
}
type shortcutSnip interface{ EmitSnip(context.Context) error }

// Composition passes the actual bar provider and native window-set dispatcher.
// Missing feature dependencies remain unavailable rather than recording success.
func nativeShortcutActions(bar shortcutBar, snip shortcutSnip, onError func(error)) shortcuts.Actions {
	return shortcuts.Actions{Error: onError,
		Snip: func(ctx context.Context) error {
			if snip == nil {
				return bridge.ErrUnavailable
			}
			return snip.EmitSnip(ctx)
		},
		Assistant: func(ctx context.Context) error {
			if bar == nil {
				return bridge.ErrUnavailable
			}
			return bar.BarToggle(ctx)
		},
		Voice: func(ctx context.Context, pressed bool) error {
			if bar == nil {
				return bridge.ErrUnavailable
			}
			return bar.Voice(ctx, pressed)
		},
	}
}

// Inputs are actual native snapshots/identity. A global shortcut may fire while
// Otto is unfocused, so source snip fallback differs from an ordinary menu.
func snipTarget(live []windows.Window, paneFocused string) string {
	if paneFocused != "" && (windows.IsApp(paneFocused) || strings.HasPrefix(paneFocused, "otto-pane-")) {
		return paneFocused
	}
	for _, window := range live {
		if window.Focused && (windows.IsApp(window.Label) || strings.HasPrefix(window.Label, "otto-pane-")) {
			return window.Label
		}
	}
	for _, window := range live {
		if window.Label == "main" {
			return "main"
		}
	}
	for _, window := range live {
		if windows.IsApp(window.Label) {
			return window.Label
		}
	}
	return ""
}
