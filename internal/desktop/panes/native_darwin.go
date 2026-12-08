//go:build darwin && cgo

package panes

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdint.h>
#include <stdlib.h>
int otto_panes_bind(uintptr_t owner,const char *label,const char *origin,void *window,void *view);
void otto_panes_execute(uintptr_t owner,uint64_t call,const char *operation,const char *args);
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"runtime/cgo"
	"sync"
	"sync/atomic"
	"unsafe"
)

var panePlatforms sync.Map
var paneCalls sync.Map
var paneSequence atomic.Uint64

type panePlatform struct {
	lifecycle sync.Mutex
	bound     bool
	backend   *Backend
	handle    cgo.Handle
}
type paneCall struct {
	platform *panePlatform
	ctx      context.Context
	done     chan paneResult
}
type paneResult struct {
	raw json.RawMessage
	err error
}

func newNativePlatform(backend *Backend) (nativePlatform, error) {
	p := &panePlatform{backend: backend}
	p.handle = cgo.NewHandle(p)
	panePlatforms.Store(uintptr(p.handle), p)
	return p, nil
}
func platformFor(owner C.uintptr_t) *panePlatform {
	value, ok := panePlatforms.Load(uintptr(owner))
	if !ok {
		return nil
	}
	return value.(*panePlatform)
}
func (p *panePlatform) bind(label, origin string, view nativebridge.NativeView) error {
	p.lifecycle.Lock()
	defer p.lifecycle.Unlock()
	if _, ok := panePlatforms.Load(uintptr(p.handle)); !ok {
		return bridge.ErrUnavailable
	}
	l, o := C.CString(label), C.CString(origin)
	defer C.free(unsafe.Pointer(l))
	defer C.free(unsafe.Pointer(o))
	if C.otto_panes_bind(C.uintptr_t(p.handle), l, o, view.Window, view.WebView) == 0 {
		return nativebridge.ErrPlatform
	}
	p.bound = true
	return nil
}
func (p *panePlatform) execute(ctx context.Context, operation string, args any) (json.RawMessage, error) {
	if !leaseValid(ctx) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, bridge.ErrUnauthorized
	}
	if _, ok := panePlatforms.Load(uintptr(p.handle)); !ok {
		return nil, bridge.ErrUnavailable
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	call := &paneCall{platform: p, ctx: ctx, done: make(chan paneResult, 1)}
	id := paneSequence.Add(1)
	paneCalls.Store(id, call)
	op, data := C.CString(operation), C.CString(string(raw))
	defer C.free(unsafe.Pointer(op))
	defer C.free(unsafe.Pointer(data))
	C.otto_panes_execute(C.uintptr_t(p.handle), C.uint64_t(id), op, data)
	select {
	case result := <-call.done:
		return result.raw, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (p *panePlatform) close(ctx context.Context) error {
	p.lifecycle.Lock()
	if !p.bound {
		if _, ok := panePlatforms.LoadAndDelete(uintptr(p.handle)); ok {
			p.handle.Delete()
		}
		p.lifecycle.Unlock()
		return nil
	}
	p.lifecycle.Unlock()
	_, err := p.execute(ctx, "close", nil)
	return err
}

//export ottoPanesAllowed
func ottoPanesAllowed(owner C.uintptr_t, call C.uint64_t) C.int {
	value, ok := paneCalls.Load(uint64(call))
	if !ok {
		return 0
	}
	task := value.(*paneCall)
	if task.platform != platformFor(owner) || !leaseValid(task.ctx) {
		return 0
	}
	return 1
}

//export ottoPanesComplete
func ottoPanesComplete(owner C.uintptr_t, call C.uint64_t, raw, failure *C.char) {
	value, ok := paneCalls.LoadAndDelete(uint64(call))
	if !ok {
		return
	}
	task := value.(*paneCall)
	result := paneResult{raw: json.RawMessage(C.GoString(raw))}
	if failure != nil {
		result.err = errors.New(C.GoString(failure))
	}
	if task.ctx.Err() != nil {
		result.err = task.ctx.Err()
	}
	task.done <- result
}

//export ottoPanesAttach
func ottoPanesAttach(owner C.uintptr_t, host, child, origin *C.char, window, view unsafe.Pointer) C.int {
	p := platformFor(owner)
	if p == nil {
		return 0
	}
	b := p.backend
	b.mu.RLock()
	adapter := b.host
	b.mu.RUnlock()
	if adapter == nil {
		return 0
	}
	hostLabel, childLabel := C.GoString(host), C.GoString(child)
	target, err := adapter.Attach(childLabel, C.GoString(origin), nativebridge.NativeView{Window: window, WebView: view})
	if err != nil {
		return 0
	}
	if err = adapter.Reparented(target, hostLabel); err != nil {
		_ = adapter.Detach(target)
		return 0
	}
	if err = adapter.Events().SetPaneOwner(hostLabel, childLabel); err != nil {
		_ = adapter.Detach(target)
		return 0
	}
	b.mu.Lock()
	b.children[hostLabel] = target.ViewID
	b.mu.Unlock()
	return 1
}

//export ottoPanesMoved
func ottoPanesMoved(owner C.uintptr_t, host, targetLabel *C.char) C.int {
	p := platformFor(owner)
	if p == nil {
		return 0
	}
	b := p.backend
	b.mu.RLock()
	adapter, id := b.host, b.children[C.GoString(host)]
	b.mu.RUnlock()
	if adapter == nil {
		return 0
	}
	if adapter.ReparentNativeView(id, C.GoString(targetLabel)) != nil {
		return 0
	}
	return 1
}

//export ottoPanesDetach
func ottoPanesDetach(owner C.uintptr_t, host *C.char) {
	p := platformFor(owner)
	if p == nil {
		return
	}
	b := p.backend
	label := C.GoString(host)
	b.mu.Lock()
	adapter, id := b.host, b.children[label]
	delete(b.children, label)
	b.mu.Unlock()
	if adapter != nil {
		target, err := adapter.CurrentTarget(id)
		if err != nil {
			target = bridge.EventTarget{ViewID: id}
		}
		_ = adapter.Detach(target)
	}
}

//export ottoPanesWindowEvent
func ottoPanesWindowEvent(owner C.uintptr_t, label *C.char, kind C.int) C.int {
	p := platformFor(owner)
	if p == nil {
		return 0
	}
	b := p.backend
	b.mu.RLock()
	service := b.service
	b.mu.RUnlock()
	if service == nil {
		return 0
	}
	name := C.GoString(label)
	switch kind {
	case 0:
		if b.closeRequested(name) {
			return 1
		}
	case 1:
		service.Resized(name)
	case 2:
		service.Destroyed(name)
	}
	return 0
}

//export ottoPanesClosed
func ottoPanesClosed(owner C.uintptr_t) {
	value, ok := panePlatforms.LoadAndDelete(uintptr(owner))
	if !ok {
		return
	}
	p := value.(*panePlatform)
	p.handle.Delete()
}
