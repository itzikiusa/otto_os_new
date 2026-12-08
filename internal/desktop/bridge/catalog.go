package bridge

// Command describes the exact source IPC name, typed argument/result and source.
// Catalog presence means inventoried, never feature implementation.
type Command struct {
	Name      string
	Arguments string
	Result    string
	Source    string
	Line      int
	required  []string
}

var commandCatalog = []Command{
	{Name: "pane_open", Arguments: "PaneOpenArgs", Result: "PaneState", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 212, required: []string{"route", "bounds"}},
	{Name: "pane_layout", Arguments: "PaneLayoutArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 277, required: []string{"bounds", "visible"}},
	{Name: "pane_state", Arguments: "NoArgs", Result: "PaneState?", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 300, required: []string{}},
	{Name: "pane_to_host", Arguments: "MessageArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 363, required: []string{"message"}},
	{Name: "pane_to_guest", Arguments: "MessageArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 376, required: []string{"message"}},
	{Name: "pane_detach", Arguments: "PaneModeArgs", Result: "PaneState", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 479, required: []string{"pane"}},
	{Name: "pane_return", Arguments: "NoArgs", Result: "PaneState", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 570, required: []string{}},
	{Name: "pane_window_action", Arguments: "PaneActionArgs", Result: "PaneState", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 618, required: []string{"action"}},
	{Name: "pane_monitors", Arguments: "NoArgs", Result: "PaneMonitor[]", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 596, required: []string{}},
	{Name: "pane_close", Arguments: "NoArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 679, required: []string{}},
	{Name: "pane_focus", Arguments: "PaneModeArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/panes.rs", Line: 577, required: []string{"pane"}},
	{Name: "daemon_status", Arguments: "NoArgs", Result: "DaemonReport", Source: "apps/desktop/src-tauri/src/supervisor.rs", Line: 652, required: []string{}},
	{Name: "daemon_start", Arguments: "NoArgs", Result: "DaemonReport", Source: "apps/desktop/src-tauri/src/supervisor.rs", Line: 668, required: []string{}},
	{Name: "daemon_restart", Arguments: "NoArgs", Result: "string", Source: "apps/desktop/src-tauri/src/supervisor.rs", Line: 673, required: []string{}},
	{Name: "daemon_install", Arguments: "NoArgs", Result: "string", Source: "apps/desktop/src-tauri/src/supervisor.rs", Line: 702, required: []string{}},
	{Name: "set_badge_count", Arguments: "BadgeArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/main.rs", Line: 274, required: []string{"count"}},
	{Name: "browser_open", Arguments: "BrowserOpenArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 72, required: []string{"id", "url", "x", "y", "width", "height"}},
	{Name: "browser_bounds", Arguments: "BrowserBoundsArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 135, required: []string{"id", "x", "y", "width", "height"}},
	{Name: "browser_navigate", Arguments: "BrowserNavigateArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 190, required: []string{"id", "url"}},
	{Name: "browser_eval", Arguments: "BrowserEvalArgs", Result: "string", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 150, required: []string{"id", "js"}},
	{Name: "browser_reload", Arguments: "IDArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 203, required: []string{"id"}},
	{Name: "browser_show", Arguments: "IDArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 212, required: []string{"id"}},
	{Name: "browser_hide", Arguments: "IDArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 221, required: []string{"id"}},
	{Name: "browser_hide_all", Arguments: "NoArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 234, required: []string{}},
	{Name: "browser_close", Arguments: "IDArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 245, required: []string{"id"}},
	{Name: "browser_close_all", Arguments: "NoArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 297, required: []string{}},
	{Name: "browser_devtools", Arguments: "IDArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/browser.rs", Line: 260, required: []string{"id"}},
	{Name: "windows_registry", Arguments: "NoArgs", Result: "string[]", Source: "apps/desktop/src-tauri/src/windows.rs", Line: 448, required: []string{}},
	{Name: "snip_get_shortcut", Arguments: "NoArgs", Result: "string", Source: "apps/desktop/src-tauri/src/snip.rs", Line: 56, required: []string{}},
	{Name: "snip_set_shortcut", Arguments: "AccelArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/snip.rs", Line: 61, required: []string{"accel"}},
	{Name: "open_snip_window", Arguments: "SnipArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/snip.rs", Line: 67, required: []string{"snipId"}},
	{Name: "shortcuts_list", Arguments: "NoArgs", Result: "ShortcutInfo[]", Source: "apps/desktop/src-tauri/src/shortcuts.rs", Line: 273, required: []string{}},
	{Name: "shortcuts_set", Arguments: "ShortcutSetArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/shortcuts.rs", Line: 292, required: []string{"id", "accel"}},
	{Name: "shortcuts_reset", Arguments: "IDArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/shortcuts.rs", Line: 298, required: []string{"id"}},
	{Name: "bar_show", Arguments: "NoArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/bar.rs", Line: 259, required: []string{}},
	{Name: "bar_hide", Arguments: "NoArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/bar.rs", Line: 264, required: []string{}},
	{Name: "bar_toggle", Arguments: "NoArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/bar.rs", Line: 269, required: []string{}},
	{Name: "bar_resize", Arguments: "BarResizeArgs", Result: "BarFrame", Source: "apps/desktop/src-tauri/src/bar.rs", Line: 285, required: []string{"height"}},
	{Name: "tray_set_status", Arguments: "TrayStatusArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/tray.rs", Line: 232, required: []string{"running", "needsYou"}},
	{Name: "tray_popover_hide", Arguments: "NoArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/tray.rs", Line: 417, required: []string{}},
	{Name: "tray_info", Arguments: "NoArgs", Result: "TrayInfo", Source: "apps/desktop/src-tauri/src/tray.rs", Line: 429, required: []string{}},
	{Name: "open_popout", Arguments: "PopoutArgs", Result: "string", Source: "apps/desktop/src-tauri/src/popout.rs", Line: 274, required: []string{"route"}},
	{Name: "open_in_otto", Arguments: "OpenInOttoArgs", Result: "unit", Source: "apps/desktop/src-tauri/src/popout.rs", Line: 305, required: []string{}},
	{Name: "open_room_window", Arguments: "RoomArgs", Result: "string", Source: "apps/desktop/src-tauri/src/rooms.rs", Line: 84, required: []string{"url"}},
	{Name: "open_host_room_window", Arguments: "HostRoomArgs", Result: "string", Source: "apps/desktop/src-tauri/src/host_rooms.rs", Line: 144, required: []string{"origin", "credential"}},
	{Name: "get_host_room_context", Arguments: "NoArgs", Result: "HostRoomContext", Source: "apps/desktop/src-tauri/src/host_rooms.rs", Line: 200, required: []string{}},
}
var commandByName = func() map[string]Command {
	m := map[string]Command{}
	for _, c := range commandCatalog {
		m[c.Name] = c
	}
	return m
}()

func Commands() []Command {
	out := append([]Command{}, commandCatalog...)
	for i := range out {
		out[i].required = append([]string{}, out[i].required...)
	}
	return out
}

type Event struct {
	Name    string
	Payload string
	Target  string
}

var eventCatalog = []Event{
	{Name: "otto://menu", Payload: "string menu ID, including snip", Target: "Focused app webview or pane owner; primary fallback; never broadcast"},
	{Name: "otto://bar-shown", Payload: "{width: number, height: number}", Target: "otto-bar"},
	{Name: "otto://bar-hidden", Payload: "unit ()", Target: "otto-bar"},
	{Name: "otto://assistant-voice", Payload: "{pressed: boolean}", Target: "otto-bar"},
	{Name: "otto://tray-shown", Payload: "unit ()", Target: "otto-tray"},
	{Name: "otto://browser-url", Payload: "[tabId: string, url: string]", Target: "Owning browser-tab host window"},
	{Name: "otto://browser-new-tab", Payload: "string URL", Target: "Owning browser-tab host window"},
	{Name: "otto://pane-state", Payload: "PaneState {host,child,mode,alwaysOnTop,fullscreen,visible} or null on close", Target: "Owning host and child; host only for null close"},
	{Name: "otto://pane-to-host", Payload: "Validated guest message JSON (GuestMsg in UI bridge)", Target: "Owning host webview"},
	{Name: "otto://pane-to-guest", Payload: "Validated host message JSON (HostMsg in UI bridge)", Target: "Owning child webview"},
	{Name: "otto://daemon-state", Payload: "DaemonReport (supervisor.rs / desktop/daemonState.ts)", Target: "Application broadcast"},
}

func Events() []Event { return append([]Event{}, eventCatalog...) }
