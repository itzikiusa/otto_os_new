package application

import (
	"fmt"
	"unsafe"
)

// MacNativeView is borrowed synchronously on AppKit main before the first
// application navigation. The callback owner must revoke/drain all borrowers
// before acknowledging native close through ReleaseClosedPrimary.
type MacNativeView struct {
	Window, WebView                  unsafe.Pointer
	WebsiteDataStoreIdentifier       string
	VerifyWebsiteDataStoreIdentifier func(expected string) bool
	ReleaseClosedPrimary             func() bool
}

// NativeInitializationError reports an inert failed native window through the
// existing Options.ErrorHandler. It never invokes the fatal process exit path.
type NativeInitializationError struct {
	WindowID uint
	Phase    string
	Err      error
}

func (e *NativeInitializationError) Error() string {
	return fmt.Sprintf("native window %d %s: %v", e.WindowID, e.Phase, e.Err)
}
func (e *NativeInitializationError) Unwrap() error { return e.Err }

// Reject every alternative representation before a Go string becomes a C
// string; in particular an embedded NUL must not select its valid prefix.
func canonicalNativeStoreIdentifier(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if value[i] != '-' {
				return false
			}
			continue
		}
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
