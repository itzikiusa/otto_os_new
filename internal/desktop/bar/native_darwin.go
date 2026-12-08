//go:build darwin && cgo

package bar

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdint.h>
#include <stdlib.h>
void otto_bar_execute(uint64_t owner,uint64_t call,const char *operation,const char *arguments);
int otto_bar_bind(uint64_t owner,void *window,void *view);
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"unsafe"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

var nativeOwners sync.Map
var nativeCalls sync.Map
var nativeSequence atomic.Uint64

type barPlatform struct {
	owner   uint64
	backend *Backend
	touched atomic.Bool
	closed  atomic.Bool
}
type barCall struct {
	platform  *barPlatform
	operation string
	ctx       context.Context
	done      chan barResult
	observe   func(nativebridge.NativeView) error
}
type barResult struct {
	raw json.RawMessage
	err error
}

func newNativePlatform(backend *Backend) (nativePlatform, error) {
	p := &barPlatform{owner: nativeSequence.Add(1), backend: backend}
	nativeOwners.Store(p.owner, p)
	return p, nil
}
func (p *barPlatform) execute(ctx context.Context, op string, args any) (json.RawMessage, error) {
	return p.call(ctx, op, args, nil)
}
func (p *barPlatform) observe(ctx context.Context, fn func(nativebridge.NativeView) error) error {
	_, err := p.call(ctx, "observe", nil, fn)
	return err
}
func (p *barPlatform) call(ctx context.Context, op string, args any, observe func(nativebridge.NativeView) error) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, ok := nativeOwners.Load(p.owner); !ok {
		return nil, bridge.ErrUnavailable
	}
	if p.closed.Load() && op != "close" {
		return nil, bridge.ErrUnavailable
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	id := nativeSequence.Add(1)
	call := &barCall{platform: p, operation: op, ctx: ctx, done: make(chan barResult, 1), observe: observe}
	nativeCalls.Store(id, call)
	operation, arguments := C.CString(op), C.CString(string(raw))
	defer C.free(unsafe.Pointer(operation))
	defer C.free(unsafe.Pointer(arguments))
	p.touched.Store(true)
	C.otto_bar_execute(C.uint64_t(p.owner), C.uint64_t(id), operation, arguments)
	select {
	case result := <-call.done:
		return result.raw, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

//export ottoBarObserve
func ottoBarObserve(owner, call C.uint64_t, window, view unsafe.Pointer) *C.char {
	value, ok := nativeCalls.Load(uint64(call))
	if !ok {
		return C.CString("native bar observation is unavailable")
	}
	pending := value.(*barCall)
	p := pending.platform
	registered, ok := nativeOwners.Load(uint64(owner))
	if !ok || registered != p || p.closed.Load() || p.backend.closed.Load() || pending.observe == nil {
		return C.CString("native bar observation owner is closed")
	}
	if err := pending.ctx.Err(); err != nil {
		return C.CString(err.Error())
	}
	if p.backend.options.CheckPanelLease == nil {
		return C.CString("native bar panel lease is unavailable")
	}
	if err := p.backend.options.CheckPanelLease(pending.ctx); err != nil {
		return C.CString(err.Error())
	}
	if err := pending.observe(nativebridge.NativeView{Window: window, WebView: view}); err != nil {
		return C.CString(err.Error())
	}
	return nil
}
func (p *barPlatform) bind(view nativebridge.NativeView) error {
	if p.closed.Load() {
		return bridge.ErrUnavailable
	}
	if C.otto_bar_bind(C.uint64_t(p.owner), view.Window, view.WebView) == 0 {
		return errors.New("native bar panel binding failed")
	}
	p.touched.Store(true)
	return nil
}
func (p *barPlatform) close(ctx context.Context) error {
	p.closed.Store(true)
	if p.touched.Load() {
		if _, err := p.execute(ctx, "close", nil); err != nil {
			return err
		}
	}
	nativeOwners.Delete(p.owner)
	return nil
}

//export ottoBarAllowed
func ottoBarAllowed(owner, call C.uint64_t) C.int {
	value, ok := nativeCalls.Load(uint64(call))
	if !ok {
		return 0
	}
	pending := value.(*barCall)
	value, ok = nativeOwners.Load(uint64(owner))
	if !ok || value != pending.platform || pending.ctx.Err() != nil || (pending.platform.closed.Load() && pending.operation != "close") {
		return 0
	}
	return 1
}

//export ottoBarComplete
func ottoBarComplete(owner, call C.uint64_t, raw, failure *C.char) {
	value, ok := nativeCalls.LoadAndDelete(uint64(call))
	if !ok {
		return
	}
	pending := value.(*barCall)
	result := barResult{raw: json.RawMessage(C.GoString(raw))}
	if failure != nil {
		result.err = errors.New(C.GoString(failure))
	}
	if err := pending.ctx.Err(); err != nil {
		result.err = err
	}
	pending.done <- result
}
