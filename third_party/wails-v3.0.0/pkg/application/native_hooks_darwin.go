//go:build darwin && !ios && !server

package application

/*
#include <stdlib.h>
#include "native_hooks_darwin.h"
*/
import "C"

import (
	"errors"
	"unsafe"
)

func nativeStoreError(status int) error {
	switch status {
	case 1:
		return errors.New("native store configuration requires AppKit main")
	case 2:
		return errors.New("invalid canonical native store identifier")
	case 3:
		return errors.New("selected native store requires macOS14 or newer")
	case 4:
		return errors.New("actual native configuration store differs from selection")
	case 5:
		return errors.New("native store configuration failed")
	default:
		return errors.New("native window creation returned no object")
	}
}
func (w *macosWebviewWindow) reportNativeInitializationError(err error) {
	// The existing host ErrorHandler owns asynchronous cleanup and error display.
	// Never turn selected-profile failure into process fatal exit or navigation.
	globalApplication.handleError(err)
}
func (w *macosWebviewWindow) prepareNativeReady() error {
	if w.parent.options.Mac.OnNativeReady == nil {
		return nil
	}
	fail := func(phase string, err error) error {
		return &NativeInitializationError{WindowID: w.parent.id, Phase: phase, Err: err}
	}
	if C.wailsOttoOnMainThread() == 0 || w.nsWindow == nil {
		return fail("native-creation", errors.New("native-ready requires AppKit main and actual native window"))
	}
	originalWindow := w.nsWindow
	originalView := C.wailsOttoNativeView(originalWindow)
	if originalView == nil {
		return fail("native-creation", errors.New("native-ready actual view unavailable"))
	}
	state := C.wailsOttoClaimNative(originalWindow, originalView)
	if state == nil {
		return fail("native-custody", errors.New("native-ready original object custody unavailable"))
	}
	w.nativeCustody = state
	released := false // accessed only after the actual AppKit-main check
	view := MacNativeView{Window: originalWindow, WebView: originalView}
	rawID := C.wailsOttoStoreIdentifier(originalView)
	if rawID != nil {
		view.WebsiteDataStoreIdentifier = C.GoString(rawID)
		C.free(unsafe.Pointer(rawID))
	}
	view.VerifyWebsiteDataStoreIdentifier = func(expected string) bool {
		if C.wailsOttoOnMainThread() == 0 {
			return false
		}
		if !canonicalNativeStoreIdentifier(expected) {
			return false
		}
		if released || w.nativeCustody != state || w.nsWindow != originalWindow || w.parent.isDestroyed() {
			return false
		}
		value := C.CString(expected)
		defer C.free(unsafe.Pointer(value))
		return C.wailsOttoVerifyStore(state, value) != 0
	}
	view.ReleaseClosedPrimary = func() bool {
		if C.wailsOttoOnMainThread() == 0 {
			return false
		}
		if released {
			return true
		}
		if w.nativeCustody != state || w.nsWindow != originalWindow {
			return false
		}
		if C.wailsOttoReleaseClosed(state) == 0 {
			return false
		}
		released = true
		w.nativeCustody = nil
		w.nsWindow = nil
		w.parent.markAsDestroyed()
		globalApplication.Window.Remove(w.parent.id)
		return true
	}
	if err := w.parent.options.Mac.OnNativeReady(view); err != nil {
		// The callback may already have attached borrowers. Keep registry, window and
		// actual view alive; public Close+its sole owner release remain available.
		return fail("native-ready-callback", err)
	}
	if released || w.nativeCustody != state || w.nsWindow != originalWindow || w.parent.isDestroyed() || C.wailsOttoNativeLive(state) == 0 {
		return fail("native-ready-callback", errors.New("native objects retired during initialization"))
	}
	return nil
}
