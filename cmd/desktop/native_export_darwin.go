//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo darwin LDFLAGS: -framework AppKit -framework WebKit
#include <stdlib.h>
int otto_native_export_run(const char *, const char *);
void otto_native_export_cancel(void);
*/
import "C"
import (
	"context"
	"runtime"
	"unsafe"
)

func nativeExportRunActual(ctx context.Context, request, assets []byte) (int, error) {
	if e := ctx.Err(); e != nil {
		return 1, e
	}
	rawRequest, rawAssets := C.CString(string(request)), C.CString(string(assets))
	defer C.free(unsafe.Pointer(rawRequest))
	defer C.free(unsafe.Pointer(rawAssets))
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	stop, joined := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(joined)
		select {
		case <-ctx.Done():
			C.otto_native_export_cancel()
		case <-stop:
		}
	}()
	code := int(C.otto_native_export_run(rawRequest, rawAssets))
	close(stop)
	<-joined
	return code, ctx.Err()
}
