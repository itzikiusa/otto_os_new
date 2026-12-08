//go:build darwin && cgo

package backgroundstate

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include "native_darwin.h"
extern void ottoBackgroundGoCallback(uintptr_t, OttoBackgroundSnapshot);
static void otto_background_go_callback(void *context, OttoBackgroundSnapshot snapshot) {
  ottoBackgroundGoCallback((uintptr_t)context, snapshot);
}
static void *otto_background_watch_go(void *window, void *view, uintptr_t token, OttoBackgroundSnapshot *initial) {
  return otto_background_start(window, view, (void *)token, otto_background_go_callback, initial);
}
*/
import "C"

import (
	"runtime/cgo"
	"sync"
	"unsafe"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

// NativeSource is bound by the primary factory to its actual view pair. It
// owns no label/target registry; Service and the existing Host fence generation.
type NativeSource struct{ view nativebridge.NativeView }

func NewNativeSource(view nativebridge.NativeView) *NativeSource { return &NativeSource{view: view} }

func nativeSnapshot(snapshot C.OttoBackgroundSnapshot) bridge.WindowBackgroundState {
	return bridge.WindowBackgroundState{
		Visible: bool(snapshot.visible), Occluded: bool(snapshot.occluded),
		BatteryConserve: bool(snapshot.batteryConserve), Revision: uint64(snapshot.revision),
	}
}

//export ottoBackgroundGoCallback
func ottoBackgroundGoCallback(token C.uintptr_t, snapshot C.OttoBackgroundSnapshot) {
	callback := cgo.Handle(token).Value().(func(bridge.WindowBackgroundState))
	callback(nativeSnapshot(snapshot))
}

func (s *NativeSource) Watch(callback func(bridge.WindowBackgroundState)) (bridge.WindowBackgroundState, func(), error) {
	if callback == nil || s.view.Window == nil || s.view.WebView == nil {
		return bridge.WindowBackgroundState{}, nil, bridge.ErrUnavailable
	}
	// ObjC retains an integer handle, never a Go pointer. Native stop removes
	// admission and synchronizes with its callbacks before Handle.Delete.
	handle := cgo.NewHandle(callback)
	var initial C.OttoBackgroundSnapshot
	observer := C.otto_background_watch_go(s.view.Window, s.view.WebView, C.uintptr_t(handle), &initial)
	if observer == nil {
		handle.Delete()
		return bridge.WindowBackgroundState{}, nil, bridge.ErrUnavailable
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			C.otto_background_stop(unsafe.Pointer(observer))
			handle.Delete()
		})
	}
	return nativeSnapshot(initial), stop, nil
}
