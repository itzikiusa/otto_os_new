//go:build darwin && cgo

package windows

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo otto_native_popouts_probe CFLAGS: -DOTTO_POPOUTS_TRACE
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdint.h>
#include <stdlib.h>
int otto_windows_bind(uintptr_t owner,void *window,void *view);
void otto_windows_execute(uintptr_t owner,uint64_t call,const char *operation,const char *arguments);
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/nativebridge"
	"runtime/cgo"
	"sync"
	"sync/atomic"
	"unsafe"
)

var platforms sync.Map
var calls sync.Map
var sequence atomic.Uint64

type windowPlatform struct {
	lifecycle sync.Mutex
	bound     bool
	handle    cgo.Handle
	factory   *Factory
}
type windowCall struct {
	platform *windowPlatform
	ctx      context.Context
	done     chan windowResult
}
type windowResult struct {
	raw json.RawMessage
	err error
}

func newNativePlatform(factory *Factory) (nativePlatform, error) {
	p := &windowPlatform{factory: factory}
	p.handle = cgo.NewHandle(p)
	platforms.Store(uintptr(p.handle), p)
	return p, nil
}
func platformFor(owner C.uintptr_t) *windowPlatform {
	value, ok := platforms.Load(uintptr(owner))
	if !ok {
		return nil
	}
	return value.(*windowPlatform)
}
func (p *windowPlatform) bind(view nativebridge.NativeView) error {
	p.lifecycle.Lock()
	defer p.lifecycle.Unlock()
	if _, ok := platforms.Load(uintptr(p.handle)); !ok {
		return errors.New("native window owner closed")
	}
	if C.otto_windows_bind(C.uintptr_t(p.handle), view.Window, view.WebView) == 0 {
		return nativebridge.ErrPlatform
	}
	p.bound = true
	return nil
}
func (p *windowPlatform) execute(ctx context.Context, operation string, arguments any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, ok := platforms.Load(uintptr(p.handle)); !ok {
		return nil, errors.New("native window owner closed")
	}
	raw, err := json.Marshal(arguments)
	if err != nil {
		return nil, err
	}
	call := &windowCall{platform: p, ctx: ctx, done: make(chan windowResult, 1)}
	id := sequence.Add(1)
	calls.Store(id, call)
	op, data := C.CString(operation), C.CString(string(raw))
	defer C.free(unsafe.Pointer(op))
	defer C.free(unsafe.Pointer(data))
	C.otto_windows_execute(C.uintptr_t(p.handle), C.uint64_t(id), op, data)
	select {
	case result := <-call.done:
		return result.raw, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (p *windowPlatform) close(ctx context.Context) error {
	p.lifecycle.Lock()
	if !p.bound {
		if _, ok := platforms.LoadAndDelete(uintptr(p.handle)); ok {
			p.handle.Delete()
		}
		p.lifecycle.Unlock()
		return nil
	}
	p.lifecycle.Unlock()
	_, err := p.execute(ctx, "close-backend", nil)
	return err
}

//export ottoWindowsAllowed
func ottoWindowsAllowed(owner C.uintptr_t, id C.uint64_t) C.int {
	value, ok := calls.Load(uint64(id))
	if !ok {
		return 0
	}
	call := value.(*windowCall)
	if call.platform != platformFor(owner) || call.ctx.Err() != nil {
		return 0
	}
	return 1
}

//export ottoWindowsComplete
func ottoWindowsComplete(owner C.uintptr_t, id C.uint64_t, raw, failure *C.char) {
	value, ok := calls.LoadAndDelete(uint64(id))
	if !ok {
		return
	}
	call := value.(*windowCall)
	result := windowResult{raw: json.RawMessage(C.GoString(raw))}
	if failure != nil {
		result.err = errors.New(C.GoString(failure))
	}
	if call.ctx.Err() != nil {
		result.err = call.ctx.Err()
	}
	call.done <- result
}

//export ottoWindowsAttach
func ottoWindowsAttach(owner C.uintptr_t, label *C.char, window, view unsafe.Pointer) C.int {
	p := platformFor(owner)
	if p == nil || p.factory.options.Attach == nil {
		return 0
	}
	if p.factory.options.Attach(C.GoString(label), nativebridge.NativeView{Window: window, WebView: view}) != nil {
		return 0
	}
	return 1
}

//export ottoWindowsCreated
func ottoWindowsCreated(owner C.uintptr_t, label, role *C.char, window, view unsafe.Pointer) {
	p := platformFor(owner)
	if p != nil && p.factory.options.Created != nil {
		p.factory.options.Created(C.GoString(label), ViewRole(C.GoString(role)), nativebridge.NativeView{Window: window, WebView: view})
	}
}

//export ottoWindowsEvent
func ottoWindowsEvent(owner C.uintptr_t, label *C.char, kind C.int) {
	p := platformFor(owner)
	if p == nil {
		return
	}
	name := C.GoString(label)
	event := EventKind(kind)
	if event == EventDestroyed && p.factory.options.Destroyed != nil {
		p.factory.options.Destroyed(name)
	}
	if p.factory.options.Event != nil {
		p.factory.options.Event(name, event)
	}
}

//export ottoWindowsClosed
func ottoWindowsClosed(owner C.uintptr_t) {
	if p := platformFor(owner); p != nil {
		platforms.Delete(uintptr(owner))
		p.handle.Delete()
	}
}
