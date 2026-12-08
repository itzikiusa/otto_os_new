//go:build darwin && cgo && otto_desktop_probe

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo otto_desktop_windows_probe CFLAGS: -DOTTO_DESKTOP_WINDOWS_PROBE
#cgo otto_desktop_lifecycle_probe CFLAGS: -DOTTO_DESKTOP_WINDOWS_PROBE -DOTTO_DESKTOP_LIFECYCLE_PROBE
#cgo otto_desktop_restore_probe CFLAGS: -DOTTO_DESKTOP_WINDOWS_PROBE -DOTTO_DESKTOP_RESTORE_PROBE
#cgo otto_desktop_roles_probe CFLAGS: -DOTTO_DESKTOP_ROLES_PROBE
#cgo LDFLAGS: -framework Cocoa -framework WebKit
void otto_desktop_probe_start(void *window, void *view, const char *output);
void otto_desktop_probe_secondary(const char *label,void *window,void *view);
void otto_desktop_probe_registry(const char *raw);
#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"fmt"
	"net"
	"os"
	"otto/internal/desktop/nativebridge"
	"path/filepath"
	"sync/atomic"
	"time"
	"unsafe"
)

// Observation exists only in this explicit test binary. The coordinator owns
// a fresh profile and absolute output PNG path; no source-profile adoption.
func observeNativeReady(view nativebridge.NativeView) {
	path := os.Getenv("OTTO_DESKTOP_PROBE_SNAPSHOT")
	if !filepath.IsAbs(path) {
		panic("desktop probe requires absolute OTTO_DESKTOP_PROBE_SNAPSHOT")
	}
	output := C.CString(path)
	defer C.free(unsafe.Pointer(output))
	C.otto_desktop_probe_start(view.Window, view.WebView, output)
}

var observationFailures atomic.Int32

//export ottoDesktopProbeFailure
func ottoDesktopProbeFailure() { observationFailures.Add(1) }

func observeDaemonJoined(address string, runErr error) error {
	observeNativeBarAfterRun()
	observeNativeBrowserAfterRun()
	observeNativeTelemetryAfterRun()
	connection, err := net.DialTimeout("tcp", address, 300*time.Millisecond)
	if connection != nil {
		connection.Close()
	}
	if err != nil && runErr == nil {
		fmt.Println("PASS owned-daemon-joined-and-listener-closed")
	} else {
		fmt.Println("FAIL owned-daemon-joined-and-listener-closed")
		observationFailures.Add(1)
	}
	if observationFailures.Load() != 0 {
		return errors.New("native desktop observation assertions failed")
	}
	return nil
}

func observeNativeSecondary(label string, view nativebridge.NativeView) {
	name := C.CString(label)
	defer C.free(unsafe.Pointer(name))
	C.otto_desktop_probe_secondary(name, view.Window, view.WebView)
}

func observeWindowRegistryBeforeRestore(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	value := C.CString(string(raw))
	defer C.free(unsafe.Pointer(value))
	C.otto_desktop_probe_registry(value)
}
