//go:build darwin && cgo

package nativebridge

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdint.h>
void otto_adapter_with_telemetry(uintptr_t owner,uint64_t id,uint64_t generation,uint64_t call);
*/
import "C"
import (
	"context"
	"otto/internal/desktop/bridge"
	"sync"
	"sync/atomic"
)

type telemetryCapture struct {
	driver *darwinDriver
	ctx    context.Context
	target bridge.EventTarget
	done   chan telemetryCaptureResult
}
type telemetryCaptureResult struct {
	facts nativeTelemetryFacts
	err   error
}

var telemetryCalls sync.Map
var telemetrySequence atomic.Uint64

func (d *darwinDriver) captureTelemetry(ctx context.Context, target bridge.EventTarget) (nativeTelemetryFacts, error) {
	if e := ctx.Err(); e != nil {
		return nativeTelemetryFacts{}, e
	}
	call := telemetrySequence.Add(1)
	task := &telemetryCapture{d, ctx, target, make(chan telemetryCaptureResult, 1)}
	telemetryCalls.Store(call, task)
	defer telemetryCalls.Delete(call)
	C.otto_adapter_with_telemetry(C.uintptr_t(d.handle), C.uint64_t(target.ViewID), C.uint64_t(target.Generation), C.uint64_t(call))
	select {
	case out := <-task.done:
		return out.facts, out.err
	case <-ctx.Done():
		return nativeTelemetryFacts{}, ctx.Err()
	case <-d.host.ctx.Done():
		return nativeTelemetryFacts{}, bridge.ErrUnauthorized
	case <-d.closed:
		return nativeTelemetryFacts{}, bridge.ErrUnauthorized
	}
}

//export ottoAdapterTelemetry
func ottoAdapterTelemetry(owner C.uintptr_t, call C.uint64_t, valid C.int, executable, bundle *C.char, appBundle C.int) {
	value, ok := telemetryCalls.LoadAndDelete(uint64(call))
	if !ok {
		return
	}
	task := value.(*telemetryCapture)
	out := telemetryCaptureResult{}
	switch {
	case task.ctx.Err() != nil:
		out.err = task.ctx.Err()
	case valid == 0 || nativeHost(owner) != task.driver || !task.driver.host.transport.TargetLive(task.target):
		out.err = bridge.ErrUnauthorized
	default:
		out.facts = nativeTelemetryFacts{C.GoString(executable), C.GoString(bundle), appBundle != 0}
	}
	task.done <- out
}
