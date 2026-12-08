// Package bridge defines Otto's native IPC contract independently of Wails' own
// application-wide bindings. Only a native WKScriptMessage callback may create
// NativeFrame metadata. A page sends Request, never its caller identity.
package bridge

import (
	"context"
	"encoding/json"
)

type Bounds struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}
type PaneMode string

const (
	Attached PaneMode = "attached"
	Side     PaneMode = "side"
	Primary  PaneMode = "primary"
)

type PaneState struct {
	Host        string   `json:"host"`
	Child       string   `json:"child"`
	Mode        PaneMode `json:"mode"`
	AlwaysOnTop bool     `json:"alwaysOnTop"`
	Fullscreen  bool     `json:"fullscreen"`
	Visible     bool     `json:"visible"`
}
type PaneMonitor struct {
	ID      uint64 `json:"id"`
	Name    string `json:"name"`
	Current bool   `json:"current"`
}
type DaemonReport struct {
	Healthy       bool    `json:"healthy"`
	Installed     bool    `json:"installed"`
	DaemonVersion *string `json:"daemon_version"`
	AppVersion    string  `json:"app_version"`
	Detail        string  `json:"detail"`
}
type ShortcutInfo struct {
	ID      string  `json:"id"`
	Label   string  `json:"label"`
	Accel   string  `json:"accel"`
	Default string  `json:"default"`
	Active  bool    `json:"active"`
	Error   *string `json:"error"`
}
type BarFrame struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Radius float64 `json:"radius"`
}
type TrayInfo struct {
	HasTray bool `json:"has_tray"`
}
type RoomCredential struct {
	RoomID   string `json:"room_id"`
	MemberID string `json:"member_id"`
	Token    string `json:"token"`
}
type HostRoomContext struct {
	Origin     string         `json:"origin"`
	Credential RoomCredential `json:"credential"`
}

// Invoke argument names are camelCase (Tauri command default), while nested
// structs retain their source serde rules. Unit results encode as JSON null.
type NoArgs struct{}
type PaneOpenArgs struct {
	Route  string `json:"route"`
	Bounds Bounds `json:"bounds"`
}
type PaneLayoutArgs struct {
	Bounds  Bounds `json:"bounds"`
	Visible bool   `json:"visible"`
}
type MessageArgs struct {
	Message json.RawMessage `json:"message"`
}
type PaneModeArgs struct {
	Pane PaneMode `json:"pane"`
}
type PaneActionArgs struct {
	Action  string  `json:"action"`
	Monitor *uint64 `json:"monitor"`
}
type BadgeArgs struct {
	Count uint32 `json:"count"`
}
type BrowserOpenArgs struct {
	ID     string  `json:"id"`
	URL    string  `json:"url"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}
type BrowserBoundsArgs struct {
	ID     string  `json:"id"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}
type BrowserNavigateArgs struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}
type BrowserEvalArgs struct {
	ID string `json:"id"`
	JS string `json:"js"`
}
type IDArgs struct {
	ID string `json:"id"`
}
type AccelArgs struct {
	Accel string `json:"accel"`
}
type SnipArgs struct {
	SnipID string `json:"snipId"`
}
type ShortcutSetArgs struct {
	ID    string `json:"id"`
	Accel string `json:"accel"`
}
type BarResizeArgs struct {
	Height float64  `json:"height"`
	Width  *float64 `json:"width"`
	Radius *float64 `json:"radius"`
}
type TrayStatusArgs struct {
	Running  uint32 `json:"running"`
	NeedsYou uint32 `json:"needsYou"`
}
type PopoutArgs struct {
	Route string  `json:"route"`
	Title *string `json:"title"`
}
type OpenInOttoArgs struct {
	Route *string `json:"route"`
}
type RoomArgs struct {
	URL string `json:"url"`
}
type HostRoomArgs struct {
	Origin     string         `json:"origin"`
	Credential RoomCredential `json:"credential"`
}

// Services expose command-specific typed operations. Nil families are explicitly
// unavailable; there is no generic success fallback, Rust proxy or CRUD shim.
// All methods execute outside the transport registry lock. Services that call
// AppKit must schedule on its main queue and reject invalidated caller leases.
type PaneService interface {
	PaneOpen(context.Context, Caller, PaneOpenArgs) (PaneState, error)
	PaneLayout(context.Context, Caller, PaneLayoutArgs) error
	PaneState(context.Context, Caller) (*PaneState, error)
	PaneToHost(context.Context, Caller, json.RawMessage) error
	PaneToGuest(context.Context, Caller, json.RawMessage) error
	PaneDetach(context.Context, Caller, PaneMode) (PaneState, error)
	PaneReturn(context.Context, Caller) (PaneState, error)
	PaneWindowAction(context.Context, Caller, PaneActionArgs) (PaneState, error)
	PaneMonitors(context.Context, Caller) ([]PaneMonitor, error)
	PaneClose(context.Context, Caller) error
	PaneFocus(context.Context, Caller, PaneMode) error
}
type DaemonService interface {
	DaemonStatus(context.Context) (DaemonReport, error)
	DaemonStart(context.Context) (DaemonReport, error)
	DaemonRestart(context.Context) (string, error)
	DaemonInstall(context.Context) (string, error)
}
type BadgeService interface {
	SetBadgeCount(context.Context, uint32) error
}
type BrowserService interface {
	BrowserOpen(context.Context, Caller, BrowserOpenArgs) error
	BrowserBounds(context.Context, Caller, BrowserBoundsArgs) error
	BrowserNavigate(context.Context, Caller, BrowserNavigateArgs) error
	BrowserEval(context.Context, Caller, BrowserEvalArgs) (string, error)
	BrowserReload(context.Context, Caller, string) error
	BrowserShow(context.Context, Caller, string) error
	BrowserHide(context.Context, Caller, string) error
	BrowserHideAll(context.Context, Caller) error
	BrowserClose(context.Context, Caller, string) error
	BrowserCloseAll(context.Context, Caller) error
	BrowserDevtools(context.Context, Caller, string) error
	BrowserClearData(context.Context, Caller) error
}
type WindowRegistryService interface {
	WindowsRegistry(context.Context) ([]string, error)
}
type SnipService interface {
	SnipGetShortcut(context.Context) (string, error)
	SnipSetShortcut(context.Context, string) error
	OpenSnipWindow(context.Context, string) error
}
type ShortcutService interface {
	ShortcutsList(context.Context) ([]ShortcutInfo, error)
	ShortcutsSet(context.Context, ShortcutSetArgs) error
	ShortcutsReset(context.Context, string) error
}
type BarService interface {
	BarShow(context.Context) error
	BarHide(context.Context) error
	BarToggle(context.Context) error
	BarResize(context.Context, BarResizeArgs) (BarFrame, error)
}
type TrayService interface {
	TraySetStatus(context.Context, TrayStatusArgs) error
	TrayPopoverHide(context.Context) error
	TrayInfo(context.Context) (TrayInfo, error)
}
type PopoutService interface {
	OpenPopout(context.Context, PopoutArgs) (string, error)
	OpenInOtto(context.Context, OpenInOttoArgs) error
}
type RoomService interface {
	OpenRoomWindow(context.Context, Caller, string) (string, error)
	OpenHostRoomWindow(context.Context, Caller, HostRoomArgs) (string, error)
	GetHostRoomContext(context.Context, Caller) (HostRoomContext, error)
}
type Services struct {
	// FrameworkRuntime is a host-only optional v3 adapter, outside source SDK catalogs.
	FrameworkRuntime     FrameworkRuntimeService
	Continuity           ContinuityService
	Builtins             BuiltinService
	BackgroundState      BackgroundStateReader
	Panes                PaneService
	Daemon               DaemonService
	Badge                BadgeService
	Browser              BrowserService
	BrowserPresentations BrowserPresentationService
	Windows              WindowRegistryService
	Snip                 SnipService
	Shortcuts            ShortcutService
	Bar                  BarService
	Tray                 TrayService
	Popout               PopoutService
	Rooms                RoomService
}
