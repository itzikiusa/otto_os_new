//go:build darwin && cgo

package shortcuts

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework Carbon -framework ApplicationServices
#include <stdint.h>
#include <stdlib.h>
void otto_shortcuts_execute(uint64_t owner,uint64_t call,const char *operation,const char *arguments);
*/
import "C"
import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/bridge"
	"sync"
	"sync/atomic"
	"unsafe"
)

var nativeOwners sync.Map
var nativeCalls sync.Map
var nativeSequence atomic.Uint64

type shortcutPlatform struct {
	owner           uint64
	backend         *Backend
	touched, closed atomic.Bool
}
type shortcutCall struct {
	platform  *shortcutPlatform
	operation string
	ctx       context.Context
	done      chan shortcutResult
}
type shortcutResult struct {
	raw json.RawMessage
	err error
}

func newNativePlatform(backend *Backend) (nativePlatform, error) {
	p := &shortcutPlatform{owner: nativeSequence.Add(1), backend: backend}
	nativeOwners.Store(p.owner, p)
	return p, nil
}
func (p *shortcutPlatform) execute(ctx context.Context, operation string, args any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, ok := nativeOwners.Load(p.owner); !ok {
		return nil, bridge.ErrUnavailable
	}
	if p.closed.Load() && operation != "close" {
		return nil, bridge.ErrUnavailable
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	id := nativeSequence.Add(1)
	call := &shortcutCall{platform: p, operation: operation, ctx: ctx, done: make(chan shortcutResult, 1)}
	nativeCalls.Store(id, call)
	op, arguments := C.CString(operation), C.CString(string(raw))
	defer C.free(unsafe.Pointer(op))
	defer C.free(unsafe.Pointer(arguments))
	p.touched.Store(true)
	C.otto_shortcuts_execute(C.uint64_t(p.owner), C.uint64_t(id), op, arguments)
	select {
	case result := <-call.done:
		return result.raw, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (p *shortcutPlatform) close(ctx context.Context) error {
	p.closed.Store(true)
	if p.touched.Load() {
		if _, err := p.execute(ctx, "close", nil); err != nil {
			return err
		}
	}
	nativeOwners.Delete(p.owner)
	return nil
}

//export ottoShortcutsAllowed
func ottoShortcutsAllowed(owner, call C.uint64_t) C.int {
	value, ok := nativeCalls.Load(uint64(call))
	if !ok {
		return 0
	}
	pending := value.(*shortcutCall)
	registered, ok := nativeOwners.Load(uint64(owner))
	if !ok || registered != pending.platform || pending.ctx.Err() != nil || (pending.platform.closed.Load() && pending.operation != "close") {
		return 0
	}
	return 1
}

//export ottoShortcutsComplete
func ottoShortcutsComplete(owner, call C.uint64_t, raw, failure *C.char) {
	value, ok := nativeCalls.LoadAndDelete(uint64(call))
	if !ok {
		return
	}
	pending := value.(*shortcutCall)
	result := shortcutResult{raw: json.RawMessage(C.GoString(raw))}
	if failure != nil {
		result.err = errors.New(C.GoString(failure))
	}
	if err := pending.ctx.Err(); err != nil {
		result.err = err
	}
	pending.done <- result
}

//export ottoShortcutsEvent
func ottoShortcutsEvent(owner, identity C.uint64_t, pressed C.int) {
	value, ok := nativeOwners.Load(uint64(owner))
	if !ok {
		return
	}
	p := value.(*shortcutPlatform)
	if !p.closed.Load() {
		p.backend.deliver(uint64(identity), pressed != 0)
	}
}
