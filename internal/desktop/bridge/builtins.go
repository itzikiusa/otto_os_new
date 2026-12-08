package bridge

import (
	"context"
	"encoding/json"
)

// Builtins are SDK/platform operations, deliberately separate from the source's
// 46 custom commands. Presence is not an implementation/success claim.
var builtinCatalog = []Command{
	{Name: "window_background_state", Arguments: "StrictNoArgs", Result: "WindowBackgroundState", Source: "owned primary native window presentation snapshot"},
	{Name: "continuity_status", Arguments: "StrictNoArgs", Result: "ContinuityStatus", Source: "owned selected-generation startup"},
	{Name: "continuity_begin", Arguments: "StrictNoArgs", Result: "ContinuityBegin", Source: "owned selected-generation startup"},
	{Name: "continuity_assert", Arguments: "ContinuityLease", Result: "ContinuityHeld", Source: "owned selected-generation startup"},
	{Name: "continuity_data_ready", Arguments: "ContinuityDataReady", Result: "ContinuityStatus", Source: "owned selected-generation startup"},
	{Name: "continuity_commit", Arguments: "ContinuityCommit", Result: "ContinuityStatus", Source: "owned selected-generation startup"},
	{Name: "continuity_abort", Arguments: "ContinuityAbort", Result: "ContinuityStatus", Source: "owned selected-generation startup"},
	{Name: "window_close", Arguments: "NoArgs", Result: "unit", Source: "core:window:allow-close"},
	{Name: "window_start_dragging", Arguments: "NoArgs", Result: "unit", Source: "core:window:allow-start-dragging"},
	{Name: "window_toggle_maximize", Arguments: "NoArgs", Result: "unit", Source: "core:window:allow-toggle-maximize"},
	{Name: "window_set_focus", Arguments: "NoArgs", Result: "unit", Source: "core:window:allow-set-focus (not granted)"},
	{Name: "webview_set_zoom", Arguments: "ZoomArgs", Result: "unit", Source: "core:webview:allow-set-webview-zoom", required: []string{"scale"}},
	{Name: "window_close_guard", Arguments: "CloseGuardArgs", Result: "unit", Source: "window.onCloseRequested", required: []string{"enabled"}},
	{Name: "window_close_decide", Arguments: "CloseDecisionArgs", Result: "unit", Source: "window.onCloseRequested continuation", required: []string{"requestId", "allow"}},
	{Name: "plugin:opener|open_url", Arguments: "OpenURLArgs", Result: "unit", Source: "tauri-plugin-opener2.7.0", required: []string{"url"}},
	{Name: "plugin:shell|open", Arguments: "ShellOpenArgs", Result: "unit", Source: "tauri-plugin-shell2.4.0", required: []string{"path"}},
	{Name: "plugin:notification|is_permission_granted", Arguments: "NoArgs", Result: "bool?", Source: "tauri-plugin-notification2.5.1"},
	{Name: "plugin:notification|request_permission", Arguments: "NoArgs", Result: "PermissionState", Source: "tauri-plugin-notification2.5.1"},
	{Name: "plugin:notification|notify", Arguments: "NotifyArgs", Result: "unit", Source: "tauri-plugin-notification2.5.1", required: []string{"options"}},
	{Name: "browser_surface_begin", Arguments: "BrowserSurfaceBeginArgs", Result: "BrowserSurfaceBeginReceipt", Source: "owned native browser presentation lifetime", required: []string{"requestId"}},
	{Name: "browser_surface_transition", Arguments: "BrowserSurfaceTransitionArgs", Result: "BrowserSurfaceTransitionReceipt", Source: "owned native browser presentation control", required: []string{"requestId", "lifetime", "revision", "desired"}},
	{Name: "browser_surface_command", Arguments: "BrowserSurfaceCommandArgs", Result: "unit|string", Source: "owned native browser presentation data", required: []string{"requestId", "lifetime", "epoch", "sequence", "operation", "id"}},
	{Name: "browser_clear_data", Arguments: "NoArgs", Result: "unit", Source: "owned isolated native browser data store"},
}
var builtinByName = func() map[string]Command {
	out := map[string]Command{}
	for _, c := range builtinCatalog {
		out[c.Name] = c
	}
	return out
}()

func BuiltinCommands() []Command {
	out := append([]Command{}, builtinCatalog...)
	for i := range out {
		out[i].required = append([]string{}, out[i].required...)
	}
	return out
}
func BuiltinEvents() []Event {
	return []Event{
		{Name: "otto://window-close-requested", Payload: "{requestId:string}", Target: "Actual invoking native view generation"},
		{Name: "otto://window-background-state", Payload: "{visible:bool,occluded:bool,batteryConserve:bool,revision:u64}", Target: "Actual primary native view generation"},
	}
}

// Optional additive capability: existing platform services need not claim a
// native snapshot until the primary observer owner is actually integrated.
type BackgroundStateReader interface {
	ReadWindowBackgroundState(context.Context, Caller) (WindowBackgroundState, error)
}

// NativeTarget is Go-only, host-derived metadata; it is never parsed from a
// page. A native host must also prove originating transport ownership.
func (c Caller) NativeTarget() EventTarget {
	return EventTarget{ViewID: c.frame.ViewID, Generation: c.frame.Generation}
}
func (t *Transport) OwnsCaller(c Caller) bool { return c.transport == t && c.Valid() }

type ZoomArgs struct {
	Scale float64 `json:"scale"`
}
type CloseGuardArgs struct {
	Enabled bool `json:"enabled"`
}
type CloseDecisionArgs struct {
	RequestID string `json:"requestId"`
	Allow     bool   `json:"allow"`
}
type OpenURLArgs struct {
	URL  string  `json:"url"`
	With *string `json:"with"`
}
type ShellOpenArgs struct {
	Path string  `json:"path"`
	With *string `json:"with"`
}
type NotificationOptions struct {
	Title *string `json:"title"`
	Body  *string `json:"body"`
	Icon  *string `json:"icon"`
	Sound *string `json:"sound"`
}
type NotifyArgs struct {
	Options NotificationOptions `json:"options"`
}
type BuiltinService interface {
	WindowClose(context.Context, Caller) error
	WindowStartDragging(context.Context, Caller) error
	WindowToggleMaximize(context.Context, Caller) error
	WindowSetFocus(context.Context, Caller) error
	WebviewSetZoom(context.Context, Caller, float64) error
	WindowCloseGuard(context.Context, Caller, bool) error
	WindowCloseDecide(context.Context, Caller, string, bool) error
	OpenURL(context.Context, Caller, OpenURLArgs) error
	ShellOpen(context.Context, Caller, ShellOpenArgs) error
	NotificationPermission(context.Context, Caller) (*bool, error)
	NotificationRequestPermission(context.Context, Caller) (string, error)
	NotificationNotify(context.Context, Caller, NotificationOptions) error
}

func builtinTyped[A any, R any](t *Transport, name string, call func(context.Context, Caller, A) (R, error)) {
	t.handlers[name] = func(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
		var args A
		if err := decodeRequired(raw, &args, builtinByName[name].required...); err != nil {
			return nil, err
		}
		return call(ctx, c, args)
	}
}
func builtinUnit[A any](t *Transport, name string, call func(context.Context, Caller, A) error) {
	builtinTyped(t, name, func(ctx context.Context, c Caller, a A) (any, error) { return nil, call(ctx, c, a) })
}
func (t *Transport) installBuiltins(s BuiltinService, background BackgroundStateReader) {
	reader, _ := s.(BackgroundStateReader)
	if background != nil {
		reader = background
	}
	t.handlers["window_background_state"] = func(ctx context.Context, caller Caller, raw json.RawMessage) (any, error) {
		if !t.OwnsCaller(caller) || !t.backgroundPrimary(caller.NativeTarget()) || !localPaneDocument(caller) {
			return nil, ErrUnauthorized
		}
		// Reuse strict additive-command decoding; original Tauri-compatible
		// argument projection intentionally accepts unknown keys elsewhere.
		if _, err := continuityArgs(raw); err != nil {
			return nil, err
		}
		if reader == nil {
			return nil, ErrUnavailable
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return reader.ReadWindowBackgroundState(ctx, caller)
	}
	if s == nil {
		return
	}
	builtinUnit(t, "window_close", func(ctx context.Context, c Caller, _ NoArgs) error { return s.WindowClose(ctx, c) })
	builtinUnit(t, "window_start_dragging", func(ctx context.Context, c Caller, _ NoArgs) error { return s.WindowStartDragging(ctx, c) })
	builtinUnit(t, "window_toggle_maximize", func(ctx context.Context, c Caller, _ NoArgs) error { return s.WindowToggleMaximize(ctx, c) })
	builtinUnit(t, "window_set_focus", func(ctx context.Context, c Caller, _ NoArgs) error { return s.WindowSetFocus(ctx, c) })
	builtinUnit(t, "webview_set_zoom", func(ctx context.Context, c Caller, a ZoomArgs) error { return s.WebviewSetZoom(ctx, c, a.Scale) })
	builtinUnit(t, "window_close_guard", func(ctx context.Context, c Caller, a CloseGuardArgs) error {
		return s.WindowCloseGuard(ctx, c, a.Enabled)
	})
	builtinUnit(t, "window_close_decide", func(ctx context.Context, c Caller, a CloseDecisionArgs) error {
		return s.WindowCloseDecide(ctx, c, a.RequestID, a.Allow)
	})
	builtinUnit(t, "plugin:opener|open_url", s.OpenURL)
	builtinUnit(t, "plugin:shell|open", s.ShellOpen)
	builtinTyped(t, "plugin:notification|is_permission_granted", func(ctx context.Context, c Caller, _ NoArgs) (*bool, error) { return s.NotificationPermission(ctx, c) })
	builtinTyped(t, "plugin:notification|request_permission", func(ctx context.Context, c Caller, _ NoArgs) (string, error) {
		return s.NotificationRequestPermission(ctx, c)
	})
	builtinUnit(t, "plugin:notification|notify", func(ctx context.Context, c Caller, a NotifyArgs) error {
		return s.NotificationNotify(ctx, c, a.Options)
	})
}
