//go:build darwin && cgo

package hostops

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdint.h>
#include <stdlib.h>
char *otto_hostops_window(void *window,void *view,int action);
char *otto_hostops_zoom(void *view,double scale);
int otto_hostops_close_guard(void *window,void *view,uintptr_t token);
char *otto_hostops_notify(const char *title,const char *body,const char *icon,const char *sound);
*/
import "C"

import (
	"context"
	"errors"
	"log"
	"os/exec"
	"runtime/cgo"
	"sync"
	"unsafe"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

type nativeBackend struct{ host NativeCallerResolver }

func NewNativeBackend(host NativeCallerResolver) (Backend, error) {
	if host == nil {
		return nil, bridge.ErrUnavailable
	}
	return &nativeBackend{host: host}, nil
}
func nativeError(raw *C.char) error {
	if raw == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(raw))
	return errors.New(C.GoString(raw))
}
func (b *nativeBackend) with(ctx context.Context, c bridge.Caller, call func(nativebridge.NativeView) error) error {
	return b.host.WithNativeCaller(ctx, c, func(view nativebridge.NativeView) error {
		if err := authorize(ctx, c); err != nil {
			return err
		}
		if view.Window == nil || view.WebView == nil {
			return bridge.ErrUnavailable
		}
		return call(view)
	})
}
func (b *nativeBackend) Window(ctx context.Context, c bridge.Caller, action WindowAction) error {
	return b.with(ctx, c, func(view nativebridge.NativeView) error {
		return nativeError(C.otto_hostops_window(view.Window, view.WebView, C.int(action)))
	})
}
func (b *nativeBackend) Zoom(ctx context.Context, c bridge.Caller, scale float64) error {
	return b.with(ctx, c, func(view nativebridge.NativeView) error {
		return nativeError(C.otto_hostops_zoom(view.WebView, C.double(scale)))
	})
}

type closeCallback struct {
	host    NativeCallerResolver
	caller  bridge.Caller
	request func() bool
}

var closeCallbacks sync.Map

func releaseCloseCallback(token uintptr) {
	if _, ok := closeCallbacks.LoadAndDelete(token); ok {
		cgo.Handle(token).Delete()
	}
}
func (b *nativeBackend) SetCloseGuard(ctx context.Context, c bridge.Caller, enabled bool, callback func() bool) error {
	return b.with(ctx, c, func(view nativebridge.NativeView) error {
		var token uintptr
		if enabled {
			record := &closeCallback{host: b.host, caller: c, request: callback}
			handle := cgo.NewHandle(record)
			token = uintptr(handle)
			closeCallbacks.Store(token, record)
		}
		if C.otto_hostops_close_guard(view.Window, view.WebView, C.uintptr_t(token)) == 0 {
			if token != 0 {
				releaseCloseCallback(token)
			}
			return bridge.ErrUnavailable
		}
		return nil
	})
}

//export ottoHostopsShouldClose
func ottoHostopsShouldClose(raw C.uintptr_t) C.int {
	value, ok := closeCallbacks.Load(uintptr(raw))
	if !ok {
		return 0
	}
	record := value.(*closeCallback)
	prevent := false
	err := record.host.WithNativeCaller(context.Background(), record.caller, func(nativebridge.NativeView) error {
		if !record.caller.Valid() {
			return bridge.ErrUnauthorized
		}
		prevent = record.request()
		return nil
	})
	if err != nil {
		return 0
	}
	if prevent {
		return 1
	}
	return 0
}

//export ottoHostopsRelease
func ottoHostopsRelease(raw C.uintptr_t) { releaseCloseCallback(uintptr(raw)) }

func (b *nativeBackend) Open(ctx context.Context, c bridge.Caller, target string, program *string) error {
	return b.with(ctx, c, func(nativebridge.NativeView) error {
		args := []string{}
		if program != nil {
			args = append(args, "-a", *program)
		}
		args = append(args, "--", target)
		// Source open::that_detached reports preparation/spawn failures, while the
		// detached OS opener owns delivery. Argument boundaries prevent escaping.
		cmd := exec.Command("/usr/bin/open", args...)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() {
			if err := cmd.Wait(); err != nil {
				log.Printf("native opener diagnostic: %v", err)
			}
		}()
		return nil
	})
}
func cOptional(raw *string) *C.char {
	if raw == nil {
		return nil
	}
	return C.CString(*raw)
}
func (b *nativeBackend) Notify(ctx context.Context, c bridge.Caller, n bridge.NotificationOptions) error {
	return b.with(ctx, c, func(nativebridge.NativeView) error {
		title, body, icon, sound := cOptional(n.Title), cOptional(n.Body), cOptional(n.Icon), cOptional(n.Sound)
		defer C.free(unsafe.Pointer(title))
		defer C.free(unsafe.Pointer(body))
		defer C.free(unsafe.Pointer(icon))
		defer C.free(unsafe.Pointer(sound))
		return nativeError(C.otto_hostops_notify(title, body, icon, sound))
	})
}
