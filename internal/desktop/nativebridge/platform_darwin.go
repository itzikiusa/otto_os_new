//go:build darwin && cgo

package nativebridge

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdint.h>
#include <pthread.h>
#include <stdlib.h>
int otto_adapter_attach(uintptr_t owner, uint64_t id, uint64_t generation, void *window, void *view, const char *label, const char *origin, const char *script);
void otto_adapter_respond(uintptr_t owner, uint64_t id, uint64_t generation, const char *json);
void otto_adapter_deliver(uintptr_t owner, uint64_t id, uint64_t generation, const char *name, const char *payload);
void otto_adapter_detach(uintptr_t owner, uint64_t id, uint64_t generation);
void otto_adapter_close(uintptr_t owner);
void otto_adapter_with_native(uintptr_t owner,uint64_t id,uint64_t generation,uint64_t call);
// Unknown pre-initialization (-1) is conservatively non-waiting too.
static int otto_adapter_is_main_thread(void) { return pthread_main_np() != 0; }
*/
import "C"

import (
	"context"
	_ "embed"
	"encoding/json"
	"runtime/cgo"
	"sync"
	"sync/atomic"
	"unsafe"

	"otto/internal/desktop/bridge"
)

//go:embed bootstrap.js
var bootstrap string

var nativeHosts sync.Map

type darwinDriver struct {
	handle cgo.Handle
	host   *Host
	once   sync.Once
	closed chan struct{}
}

func newDriver(host *Host) (nativeDriver, error) {
	driver := &darwinDriver{host: host, closed: make(chan struct{})}
	driver.handle = cgo.NewHandle(driver)
	nativeHosts.Store(uintptr(driver.handle), driver)
	return driver, nil
}
func nativeHost(owner C.uintptr_t) *darwinDriver {
	value, ok := nativeHosts.Load(uintptr(owner))
	if !ok {
		return nil
	}
	return value.(*darwinDriver)
}
func (d *darwinDriver) attach(target bridge.EventTarget, label, origin string, view NativeView) error {
	cLabel, cOrigin, cScript := C.CString(label), C.CString(origin), C.CString(bootstrap)
	defer C.free(unsafe.Pointer(cLabel))
	defer C.free(unsafe.Pointer(cOrigin))
	defer C.free(unsafe.Pointer(cScript))
	if C.otto_adapter_attach(C.uintptr_t(d.handle), C.uint64_t(target.ViewID), C.uint64_t(target.Generation), view.Window, view.WebView, cLabel, cOrigin, cScript) == 0 {
		return ErrPlatform
	}
	return nil
}
func (d *darwinDriver) respond(target bridge.EventTarget, response Response) {
	raw, err := json.Marshal(response)
	if err != nil {
		return
	}
	data := C.CString(string(raw))
	defer C.free(unsafe.Pointer(data))
	C.otto_adapter_respond(C.uintptr_t(d.handle), C.uint64_t(target.ViewID), C.uint64_t(target.Generation), data)
}
func (d *darwinDriver) deliver(ctx context.Context, target bridge.EventTarget, name string, payload json.RawMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !d.host.transport.TargetLive(target) {
		return bridge.ErrUnauthorized
	}
	cName, cPayload := C.CString(name), C.CString(string(payload))
	defer C.free(unsafe.Pointer(cName))
	defer C.free(unsafe.Pointer(cPayload))
	C.otto_adapter_deliver(C.uintptr_t(d.handle), C.uint64_t(target.ViewID), C.uint64_t(target.Generation), cName, cPayload)
	return nil
}
func (d *darwinDriver) detach(target bridge.EventTarget) {
	C.otto_adapter_detach(C.uintptr_t(d.handle), C.uint64_t(target.ViewID), C.uint64_t(target.Generation))
}
func (d *darwinDriver) close(ctx context.Context) error {
	d.once.Do(func() { C.otto_adapter_close(C.uintptr_t(d.handle)) })
	select {
	case <-d.closed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *darwinDriver) nativeMainThread() bool { return C.otto_adapter_is_main_thread() != 0 }

//export ottoAdapterBootstrap
func ottoAdapterBootstrap(owner C.uintptr_t, id C.uint64_t, generation C.uint64_t, mainFrame C.int, rawURL, rawOrigin, label, origin *C.char) C.uint64_t {
	driver := nativeHost(owner)
	if driver == nil {
		return 0
	}
	frame := NativeMessage{ViewID: uint64(id), Generation: uint64(generation), MainFrame: mainFrame != 0, URL: C.GoString(rawURL), Origin: C.GoString(rawOrigin)}
	var target bridge.EventTarget
	var err error
	if generation == 0 {
		// Metadata comes from the retained native attachment, never message.body.
		target, err = driver.host.register(frame.ViewID, C.GoString(label), C.GoString(origin))
		if err == nil {
			frame.Generation = target.Generation
			if !driver.host.authorized(frame) {
				_ = driver.host.revoke(frame.ViewID, target.Generation)
				err = bridge.ErrUnauthorized
			}
		}
	} else {
		target, err = driver.host.documentReady(frame)
	}
	if err != nil {
		driver.host.rejected(frame.ViewID, "bootstrap-unauthorized")
		return 0
	}
	return C.uint64_t(target.Generation)
}

//export ottoAdapterRequest
func ottoAdapterRequest(owner C.uintptr_t, id, generation C.uint64_t, mainFrame C.int, rawURL, rawOrigin, raw *C.char) {
	driver := nativeHost(owner)
	if driver == nil {
		return
	}
	frame := NativeMessage{ViewID: uint64(id), Generation: uint64(generation), MainFrame: mainFrame != 0, URL: C.GoString(rawURL), Origin: C.GoString(rawOrigin)}
	body := json.RawMessage(C.GoString(raw))
	// Service work must not block AppKit. All owned native side effects and
	// final JS delivery return to its queue with the original generation.
	go func() {
		response := driver.host.request(driver.host.ctx, frame, body)
		driver.respond(bridge.EventTarget{ViewID: frame.ViewID, Generation: frame.Generation}, response)
	}()
}

//export ottoAdapterRevoke
func ottoAdapterRevoke(owner C.uintptr_t, id, generation C.uint64_t) {
	if driver := nativeHost(owner); driver != nil {
		_ = driver.host.revoke(uint64(id), uint64(generation))
	}
}

//export ottoAdapterRejected
func ottoAdapterRejected(owner C.uintptr_t, id C.uint64_t, reason *C.char) {
	if driver := nativeHost(owner); driver != nil {
		driver.host.rejected(uint64(id), C.GoString(reason))
	}
}

//export ottoAdapterClosed
func ottoAdapterClosed(owner C.uintptr_t) {
	value, ok := nativeHosts.LoadAndDelete(uintptr(owner))
	if !ok {
		return
	}
	driver := value.(*darwinDriver)
	nativeCalls.Range(func(key, value any) bool {
		task := value.(*nativeCall)
		if task.driver == driver {
			if _, ok := nativeCalls.LoadAndDelete(key); ok {
				task.complete(bridge.ErrUnauthorized)
			}
		}
		return true
	})
	driver.handle.Delete()
	close(driver.closed)
}

//export ottoAdapterContext
func ottoAdapterContext(owner C.uintptr_t, id, generation C.uint64_t) *C.char {
	driver := nativeHost(owner)
	if driver == nil {
		return nil
	}
	metadata, err := driver.host.contextFor(bridge.EventTarget{ViewID: uint64(id), Generation: uint64(generation)})
	if err != nil {
		return nil
	}
	raw, err := json.Marshal(metadata)
	if err != nil {
		return nil
	}
	return C.CString(string(raw))
}

// Integer task IDs cross C; Go closures and contexts stay in Go-owned state.
var nativeCallSequence atomic.Uint64
var nativeCalls sync.Map

type nativeCall struct {
	driver      *darwinDriver
	ctx         context.Context
	caller      bridge.Caller
	fn          func(NativeView) error
	done        chan error
	acknowledge func()
	completed   sync.Once
}

func (task *nativeCall) complete(err error) {
	task.completed.Do(func() {
		task.done <- err
		if task.acknowledge != nil {
			task.acknowledge()
		}
	})
}

func (d *darwinDriver) withCaller(ctx context.Context, caller bridge.Caller, fn func(NativeView) error) error {
	return d.withCallerMode(ctx, caller, fn, false)
}

func (d *darwinDriver) withCallerJoined(ctx context.Context, caller bridge.Caller, fn func(NativeView) error) error {
	return d.withCallerMode(ctx, caller, fn, true)
}

func (d *darwinDriver) withCallerMode(ctx context.Context, caller bridge.Caller, fn func(NativeView) error, joined bool) error {
	return d.withCallerAccepted(ctx, caller, fn, joined, nil)
}

func (d *darwinDriver) withCallerAccepted(ctx context.Context, caller bridge.Caller, fn func(NativeView) error, joined bool, acknowledge func()) error {
	if err := ctx.Err(); err != nil {
		if acknowledge != nil {
			acknowledge()
		}
		return err
	}
	task := &nativeCall{driver: d, ctx: ctx, caller: caller, fn: fn, done: make(chan error, 1), acknowledge: acknowledge}
	id := nativeCallSequence.Add(1)
	nativeCalls.Store(id, task)
	target := caller.NativeTarget()
	C.otto_adapter_with_native(C.uintptr_t(d.handle), C.uint64_t(target.ViewID), C.uint64_t(target.Generation), C.uint64_t(id))
	return waitNativeCall(ctx, task.done, joined)
}

func waitNativeCall(ctx context.Context, done <-chan error, joined bool) error {
	if joined {
		// Only the original dispatch acknowledgment completes an admitted
		// callback. The callback checks ctx before entry and signals after fn.
		return <-done
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

//export ottoAdapterWithNative
func ottoAdapterWithNative(owner C.uintptr_t, call C.uint64_t, window, view unsafe.Pointer) {
	value, ok := nativeCalls.LoadAndDelete(uint64(call))
	if !ok {
		return
	}
	task := value.(*nativeCall)
	var err error
	switch {
	case task.ctx.Err() != nil:
		err = task.ctx.Err()
	case nativeHost(owner) != task.driver || !task.driver.host.transport.OwnsCaller(task.caller) || window == nil || view == nil:
		err = bridge.ErrUnauthorized
	default:
		err = task.fn(NativeView{Window: window, WebView: view})
	}
	task.complete(err)
}
