//go:build darwin && cgo

package rooms

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
char *otto_rooms_native_url(void *window,void *view);
*/
import "C"
import (
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"unsafe"
)

func nativeURLSupported() bool { return true }
func nativeURL(view nativebridge.NativeView) (string, error) {
	value := C.otto_rooms_native_url(view.Window, view.WebView)
	if value == nil {
		return "", bridge.ErrUnauthorized
	}
	defer C.free(unsafe.Pointer(value))
	return C.GoString(value), nil
}
