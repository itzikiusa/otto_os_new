package bridge

import "context"

func (t *Transport) install(s Services) {
	if s.Panes != nil {
		typed(t, "pane_open", func(ctx context.Context, c Caller, a PaneOpenArgs) (PaneState, error) {
			return s.Panes.PaneOpen(ctx, c, a)
		})
		unit(t, "pane_layout", func(ctx context.Context, c Caller, a PaneLayoutArgs) error { return s.Panes.PaneLayout(ctx, c, a) })
		typed(t, "pane_state", func(ctx context.Context, c Caller, a NoArgs) (*PaneState, error) { return s.Panes.PaneState(ctx, c) })
		unit(t, "pane_to_host", func(ctx context.Context, c Caller, a MessageArgs) error { return s.Panes.PaneToHost(ctx, c, a.Message) })
		unit(t, "pane_to_guest", func(ctx context.Context, c Caller, a MessageArgs) error {
			return s.Panes.PaneToGuest(ctx, c, a.Message)
		})
		typed(t, "pane_detach", func(ctx context.Context, c Caller, a PaneModeArgs) (PaneState, error) {
			return s.Panes.PaneDetach(ctx, c, a.Pane)
		})
		typed(t, "pane_return", func(ctx context.Context, c Caller, a NoArgs) (PaneState, error) { return s.Panes.PaneReturn(ctx, c) })
		typed(t, "pane_window_action", func(ctx context.Context, c Caller, a PaneActionArgs) (PaneState, error) {
			return s.Panes.PaneWindowAction(ctx, c, a)
		})
		typed(t, "pane_monitors", func(ctx context.Context, c Caller, a NoArgs) ([]PaneMonitor, error) {
			values, err := s.Panes.PaneMonitors(ctx, c)
			return nonnil(values), err
		})
		unit(t, "pane_close", func(ctx context.Context, c Caller, a NoArgs) error { return s.Panes.PaneClose(ctx, c) })
		unit(t, "pane_focus", func(ctx context.Context, c Caller, a PaneModeArgs) error { return s.Panes.PaneFocus(ctx, c, a.Pane) })
	}
	if s.Daemon != nil {
		typed(t, "daemon_status", func(ctx context.Context, c Caller, a NoArgs) (DaemonReport, error) { return s.Daemon.DaemonStatus(ctx) })
		typed(t, "daemon_start", func(ctx context.Context, c Caller, a NoArgs) (DaemonReport, error) { return s.Daemon.DaemonStart(ctx) })
		typed(t, "daemon_restart", func(ctx context.Context, c Caller, a NoArgs) (string, error) { return s.Daemon.DaemonRestart(ctx) })
		typed(t, "daemon_install", func(ctx context.Context, c Caller, a NoArgs) (string, error) { return s.Daemon.DaemonInstall(ctx) })
	}
	if s.Badge != nil {
		unit(t, "set_badge_count", func(ctx context.Context, c Caller, a BadgeArgs) error {
			if c.Label() != "main" {
				return nil
			}
			return s.Badge.SetBadgeCount(ctx, a.Count)
		})
	}
	if s.Browser != nil {
		unit(t, "browser_open", func(ctx context.Context, c Caller, a BrowserOpenArgs) error { return s.Browser.BrowserOpen(ctx, c, a) })
		unit(t, "browser_bounds", func(ctx context.Context, c Caller, a BrowserBoundsArgs) error {
			return s.Browser.BrowserBounds(ctx, c, a)
		})
		unit(t, "browser_navigate", func(ctx context.Context, c Caller, a BrowserNavigateArgs) error {
			return s.Browser.BrowserNavigate(ctx, c, a)
		})
		typed(t, "browser_eval", func(ctx context.Context, c Caller, a BrowserEvalArgs) (string, error) {
			return s.Browser.BrowserEval(ctx, c, a)
		})
		unit(t, "browser_reload", func(ctx context.Context, c Caller, a IDArgs) error { return s.Browser.BrowserReload(ctx, c, a.ID) })
		unit(t, "browser_show", func(ctx context.Context, c Caller, a IDArgs) error { return s.Browser.BrowserShow(ctx, c, a.ID) })
		unit(t, "browser_hide", func(ctx context.Context, c Caller, a IDArgs) error { return s.Browser.BrowserHide(ctx, c, a.ID) })
		unit(t, "browser_hide_all", func(ctx context.Context, c Caller, a NoArgs) error { return s.Browser.BrowserHideAll(ctx, c) })
		unit(t, "browser_close", func(ctx context.Context, c Caller, a IDArgs) error { return s.Browser.BrowserClose(ctx, c, a.ID) })
		unit(t, "browser_close_all", func(ctx context.Context, c Caller, a NoArgs) error { return s.Browser.BrowserCloseAll(ctx, c) })
		unit(t, "browser_devtools", func(ctx context.Context, c Caller, a IDArgs) error { return s.Browser.BrowserDevtools(ctx, c, a.ID) })
		builtinUnit(t, "browser_clear_data", func(ctx context.Context, c Caller, _ NoArgs) error { return s.Browser.BrowserClearData(ctx, c) })
	}
	if s.Windows != nil {
		typed(t, "windows_registry", func(ctx context.Context, c Caller, a NoArgs) ([]string, error) {
			values, err := s.Windows.WindowsRegistry(ctx)
			return nonnil(values), err
		})
	}
	if s.Snip != nil {
		typed(t, "snip_get_shortcut", func(ctx context.Context, c Caller, a NoArgs) (string, error) { return s.Snip.SnipGetShortcut(ctx) })
		unit(t, "snip_set_shortcut", func(ctx context.Context, c Caller, a AccelArgs) error { return s.Snip.SnipSetShortcut(ctx, a.Accel) })
		unit(t, "open_snip_window", func(ctx context.Context, c Caller, a SnipArgs) error { return s.Snip.OpenSnipWindow(ctx, a.SnipID) })
	}
	if s.Shortcuts != nil {
		typed(t, "shortcuts_list", func(ctx context.Context, c Caller, a NoArgs) ([]ShortcutInfo, error) {
			values, err := s.Shortcuts.ShortcutsList(ctx)
			return nonnil(values), err
		})
		unit(t, "shortcuts_set", func(ctx context.Context, c Caller, a ShortcutSetArgs) error { return s.Shortcuts.ShortcutsSet(ctx, a) })
		unit(t, "shortcuts_reset", func(ctx context.Context, c Caller, a IDArgs) error { return s.Shortcuts.ShortcutsReset(ctx, a.ID) })
	}
	if s.Bar != nil {
		unit(t, "bar_show", func(ctx context.Context, c Caller, a NoArgs) error { return s.Bar.BarShow(ctx) })
		unit(t, "bar_hide", func(ctx context.Context, c Caller, a NoArgs) error { return s.Bar.BarHide(ctx) })
		unit(t, "bar_toggle", func(ctx context.Context, c Caller, a NoArgs) error { return s.Bar.BarToggle(ctx) })
		typed(t, "bar_resize", func(ctx context.Context, c Caller, a BarResizeArgs) (BarFrame, error) { return s.Bar.BarResize(ctx, a) })
	}
	if s.Tray != nil {
		unit(t, "tray_set_status", func(ctx context.Context, c Caller, a TrayStatusArgs) error { return s.Tray.TraySetStatus(ctx, a) })
		unit(t, "tray_popover_hide", func(ctx context.Context, c Caller, a NoArgs) error { return s.Tray.TrayPopoverHide(ctx) })
		typed(t, "tray_info", func(ctx context.Context, c Caller, a NoArgs) (TrayInfo, error) { return s.Tray.TrayInfo(ctx) })
	}
	if s.Popout != nil {
		typed(t, "open_popout", func(ctx context.Context, c Caller, a PopoutArgs) (string, error) { return s.Popout.OpenPopout(ctx, a) })
		unit(t, "open_in_otto", func(ctx context.Context, c Caller, a OpenInOttoArgs) error { return s.Popout.OpenInOtto(ctx, a) })
	}
	if s.Rooms != nil {
		typed(t, "open_room_window", func(ctx context.Context, c Caller, a RoomArgs) (string, error) {
			return s.Rooms.OpenRoomWindow(ctx, c, a.URL)
		})
		typed(t, "open_host_room_window", func(ctx context.Context, c Caller, a HostRoomArgs) (string, error) {
			return s.Rooms.OpenHostRoomWindow(ctx, c, a)
		})
		typed(t, "get_host_room_context", func(ctx context.Context, c Caller, a NoArgs) (HostRoomContext, error) {
			return s.Rooms.GetHostRoomContext(ctx, c)
		})
	}
}
