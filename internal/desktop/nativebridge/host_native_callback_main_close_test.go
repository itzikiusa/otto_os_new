package nativebridge

import (
	"context"
	"testing"
	"time"
)

// Pure Go main-queue contract only. The actual NSThread predicate and nested
// nativeWillClose path require the separate real AppKit acceptance fixture.
type mainDrainCallerDriver struct{ *drainCallerDriver }

func (*mainDrainCallerDriver) nativeMainThread() bool { return true }

func TestHostCloseOnCallbackMainFencesWithoutWaitingOnItself(t *testing.T) {
	host, caller, driver := newDrainCaller(t)
	host.driver = &mainDrainCallerDriver{driver}
	ctx, cancel := context.WithCancel(context.Background())
	inner, stopInner := context.WithCancel(context.Background())
	callerExit := make(chan struct{})
	innerResult := make(chan error, 1)
	defer func() {
		stopInner()
		cancel()
		drainWait(t, callerExit, "main-close caller did not finish")
		drainFinishWorkers(t, driver)
	}()
	go func() {
		defer close(callerExit)
		_ = host.WithNativeCaller(ctx, caller, func(NativeView) error {
			innerResult <- host.Close(inner)
			return nil
		})
	}()
	task := drainAccepted(t, driver)
	task.releaseEntry()
	select {
	case err := <-innerResult:
		if err == nil {
			t.Error("main callback falsely reported positive close before its own ACK")
		}
	case <-time.After(20 * time.Millisecond):
		t.Error("Host.Close blocked the callback/main queue waiting on itself")
		stopInner() // Fixture retains and joins even a self-waiting broken fix.
		select {
		case <-innerResult:
		case <-time.After(time.Second):
			t.Fatal("inner close ignored cancellation")
		}
	}
	if driver.closes.Load() != 0 {
		t.Error("main callback retired native driver before returning")
	}
	drainWait(t, task.fnReturned, "main callback did not unwind")
	cancel()
	task.releaseACK()
	drainWait(t, task.acknowledged, "main callback dispatch did not acknowledge")
	drainWait(t, callerExit, "ordinary main-close caller did not return")
	if err := host.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if driver.closes.Load() != 1 {
		t.Fatalf("original owner finalization count=%d want1", driver.closes.Load())
	}
}
