package mac

import "unsafe"

// NativeView contains borrowed AppKit objects. Access only during OnNativeReady
// on the main thread. Wails owns both objects; never release or replace them directly.
// Native code scheduling later work must use weak references and revalidate
// lifetime on the main queue. These are NOT stable integer window identifiers.
type NativeView struct {
	Window  unsafe.Pointer
	WebView unsafe.Pointer
	// Actual native named store observation; empty for default/older macOS.
	WebsiteDataStoreIdentifier string
	// Main-thread-only capability tied to these original native objects.
	// Re-read actual WK configuration before granting host import authority.
	VerifyWebsiteDataStoreIdentifier func(expected string) bool
	// ReleaseClosedPrimary lets Wails release its primary objects after the
	// host receives the actual native window-will-close event. Call only on the
	// AppKit main thread during this Wails Run, after revoking the host's bridge.
	// OnNativeReady opts into explicit primary close ownership, disabling
	// NSWindow automatic release so this callback balances Wails ownership once.
	// It preserves the Wails application/menu/asset service for other windows.
	// The boolean reports whether the pinned native identity was released.
	ReleaseClosedPrimary func() bool
}

//type ActivationPolicy int
//
//const (
//	NSApplicationActivationPolicyRegular    ActivationPolicy = 0
//	NSApplicationActivationPolicyAccessory  ActivationPolicy = 1
//	NSApplicationActivationPolicyProhibited ActivationPolicy = 2
//)

type AboutInfo struct {
	Title   string
	Message string
	Icon    []byte
}

// Options are options specific to Mac
type Options struct {
	// Host-owned persistent UUID; empty preserves legacy default WebKit storage.
	// macOS <14 keeps ordinary compatibility but supplies no named-store proof.
	WebsiteDataStoreIdentifier string

	// OnNativeReady runs synchronously on the main thread after Wails creates
	// the window, webview and their delegates, BEFORE the initial navigation.
	// Install document-start scripts here; app delegate/menu setup follows in Run.
	// Never block waiting for DOM callbacks or invoke a nested application loop.
	OnNativeReady        func(NativeView) `json:"-"`
	TitleBar             *TitleBar
	Appearance           AppearanceType
	ContentProtection    bool
	WebviewIsTransparent bool
	WindowIsTranslucent  bool
	Preferences          *Preferences
	DisableZoom          bool
	// ActivationPolicy     ActivationPolicy
	About      *AboutInfo
	OnFileOpen func(filePath string) `json:"-"`
	OnUrlOpen  func(filePath string) `json:"-"`
	// URLHandlers          map[string]func(string)

	// DisableEscapeExitsFullscreen prevents the Escape key from exiting fullscreen mode.
	// When true, web content can handle the Escape key (e.g., to close modals) without
	// triggering the macOS system behaviour that exits the fullscreen window.
	DisableEscapeExitsFullscreen bool
}
