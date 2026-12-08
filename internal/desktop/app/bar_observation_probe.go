//go:build darwin && cgo && otto_desktop_probe && otto_desktop_roles_probe && otto_desktop_bar_probe

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks -DOTTO_DESKTOP_BAR_PROBE
#cgo LDFLAGS: -framework Cocoa -framework WebKit
int otto_desktop_bar_observe(int stage,void *window,void *view);
int otto_desktop_bar_ask_menu(void *menu);
int otto_desktop_bar_after_run(void);
*/
import "C"
import (
	"context"
	"errors"
	"fmt"
	"os"
	"otto/internal/desktop/bar"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/tray"
	"sync"
	"time"
)

var barActionsMu sync.RWMutex
var barObservationBackend *bar.Backend
var barObservationTray *tray.Backend
var barObservationService *bar.Service

// This tagged hook stores Go provider owners only. Native handles remain
// borrowed exclusively inside their real AppKit observation callback.
func observeNativeBarActions(b *bar.Backend, t *tray.Backend, s *bar.Service) {
	barActionsMu.Lock()
	defer barActionsMu.Unlock()
	barObservationBackend = b
	barObservationTray = t
	barObservationService = s
}

//export ottoDesktopBarObserve
func ottoDesktopBarObserve(stage C.int) C.int {
	barActionsMu.RLock()
	b := barObservationBackend
	barActionsMu.RUnlock()
	if b == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := b.WithNativeState(ctx, func(view nativebridge.NativeView) error {
		if C.otto_desktop_bar_observe(stage, view.Window, view.WebView) == 0 {
			return errors.New("actual app bar observation failed")
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "actual app bar:", err)
		return 0
	}
	return 1
}

//export ottoDesktopBarAsk
func ottoDesktopBarAsk() C.int {
	barActionsMu.RLock()
	t := barObservationTray
	barActionsMu.RUnlock()
	if t == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := t.WithNativeState(ctx, func(state tray.NativeState) error {
		if C.otto_desktop_bar_ask_menu(state.Menu) == 0 {
			return errors.New("actual Ask menu dispatch failed")
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "actual app Ask:", err)
		return 0
	}
	return 1
}

//export ottoDesktopBarVoice
func ottoDesktopBarVoice(pressed C.int) C.int {
	barActionsMu.RLock()
	s := barObservationService
	barActionsMu.RUnlock()
	if s == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if s.Voice(ctx, pressed != 0) != nil {
		return 0
	}
	return 1
}
func observeNativeBarAfterRun() {
	if C.otto_desktop_bar_after_run() == 0 {
		return
	}
	barActionsMu.RLock()
	b := barObservationBackend
	barActionsMu.RUnlock()
	called := false
	valid := b != nil
	if b != nil {
		err := b.WithNativeState(context.Background(), func(nativebridge.NativeView) error { called = true; return nil })
		valid = errors.Is(err, bridge.ErrUnavailable) && !called
	}
	if valid {
		fmt.Println("PASS actual-app-owned-shutdown-revokes-bar-borrowed-lease")
	} else {
		fmt.Println("FAIL actual-app-owned-shutdown-revokes-bar-borrowed-lease")
		observationFailures.Add(1)
	}
}
