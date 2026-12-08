//go:build darwin && cgo && otto_desktop_probe && otto_desktop_roles_probe

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_desktop_roles_created(const char *label,const char *role,void *window,void *view);
*/
import "C"

import (
	"context"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
	"sync"
	"time"
	"unsafe"
)

var roleProbeShowTray func(context.Context) error
var roleProbeActionsMu sync.RWMutex

func observeNativeRoleActions(showTray func(context.Context) error) {
	roleProbeActionsMu.Lock()
	defer roleProbeActionsMu.Unlock()
	roleProbeShowTray = showTray
}

//export ottoDesktopRoleShowTray
func ottoDesktopRoleShowTray() C.int {
	roleProbeActionsMu.RLock()
	show := roleProbeShowTray
	roleProbeActionsMu.RUnlock()
	if show == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if show(ctx) != nil {
		return 0
	}
	return 1
}

func observeNativeRole(label string, role windows.ViewRole, view nativebridge.NativeView) {
	name, kind := C.CString(label), C.CString(string(role))
	defer C.free(unsafe.Pointer(name))
	defer C.free(unsafe.Pointer(kind))
	C.otto_desktop_roles_created(name, kind, view.Window, view.WebView)
}
