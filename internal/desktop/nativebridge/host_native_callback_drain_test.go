package nativebridge

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/desktop/bridge"
)

// This fake owns only Go callbacks. Actual AppKit dispatch, NSWindow tracking,
// synchronous nativeWillClose and WK identity require separate native gates.
// Its ordinary cancellation and pre-entry rejection model the real dispatcher;
// completion is deliberately held after fn returns to distinguish fn-return
// tracking from the original dispatch acknowledgment required by Host.Close.
type drainCallbackTask struct {
	enter        chan struct{}
	allowACK     chan struct{}
	fnReturned   chan struct{}
	acknowledged chan struct{}
	done         chan error
	enterOnce    sync.Once
	ackOnce      sync.Once
}

func (task *drainCallbackTask) releaseEntry() { task.enterOnce.Do(func() { close(task.enter) }) }
func (task *drainCallbackTask) releaseACK()   { task.ackOnce.Do(func() { close(task.allowACK) }) }

type drainCallerDriver struct {
	*callerDriver
	accepted   chan *drainCallbackTask
	mu         sync.Mutex
	tasks      []*drainCallbackTask
	workers    sync.WaitGroup
	dispatches atomic.Int32
	closes     atomic.Int32
}

func newDrainCaller(t *testing.T) (*Host, bridge.Caller, *drainCallerDriver) {
	t.Helper()
	base := &callerDriver{}
	host, caller := captured(t, base)
	driver := &drainCallerDriver{callerDriver: base, accepted: make(chan *drainCallbackTask, 8)}
	host.driver = driver
	return host, caller, driver
}

func (driver *drainCallerDriver) close(context.Context) error {
	driver.closes.Add(1)
	return nil
}

func (driver *drainCallerDriver) withCaller(ctx context.Context, caller bridge.Caller, fn func(NativeView) error) error {
	return driver.dispatch(ctx, caller, fn, false, nil)
}

func (driver *drainCallerDriver) withCallerJoined(ctx context.Context, caller bridge.Caller, fn func(NativeView) error) error {
	return driver.dispatch(ctx, caller, fn, true, nil)
}

// Completion hook shape proposed for the small private Darwin integration.
// Before the fix, Host uses withCaller, so the same public behavioral tests
// expose the missing Host lifetime without requiring a missing-symbol RED.
func (driver *drainCallerDriver) withCallerAccepted(ctx context.Context, caller bridge.Caller, fn func(NativeView) error, joined bool, acknowledge func()) error {
	return driver.dispatch(ctx, caller, fn, joined, acknowledge)
}

func (driver *drainCallerDriver) dispatch(ctx context.Context, _ bridge.Caller, fn func(NativeView) error, joined bool, acknowledge func()) error {
	task := &drainCallbackTask{enter: make(chan struct{}), allowACK: make(chan struct{}), fnReturned: make(chan struct{}), acknowledged: make(chan struct{}), done: make(chan error, 1)}
	driver.mu.Lock()
	driver.tasks = append(driver.tasks, task)
	driver.workers.Add(1)
	driver.dispatches.Add(1)
	driver.mu.Unlock()
	go func() {
		defer driver.workers.Done()
		<-task.enter
		err := ctx.Err()
		if err == nil {
			err = fn(driver.view)
		}
		close(task.fnReturned)
		<-task.allowACK
		task.done <- err
		if acknowledge != nil {
			acknowledge()
		}
		close(task.acknowledged)
	}()
	driver.accepted <- task
	if joined {
		return <-task.done
	}
	select {
	case err := <-task.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func drainWait(t *testing.T, done <-chan struct{}, why string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal(why)
	}
}

func drainAccepted(t *testing.T, driver *drainCallerDriver) *drainCallbackTask {
	t.Helper()
	select {
	case task := <-driver.accepted:
		return task
	case <-time.After(time.Second):
		t.Fatal("actual platform dispatch did not accept callback")
		return nil
	}
}

func drainClosePending(t *testing.T, result <-chan error, driver *drainCallerDriver, why string) {
	t.Helper()
	select {
	case err := <-result:
		t.Fatalf("Host.Close returned before actual accepted callback acknowledgment (%s): %v", why, err)
	case <-time.After(20 * time.Millisecond):
	}
	if driver.closes.Load() != 0 {
		t.Fatalf("logical native close ran before accepted callback acknowledgment (%s)", why)
	}
}

func drainFinishWorkers(t *testing.T, driver *drainCallerDriver) {
	t.Helper()
	driver.mu.Lock()
	for _, task := range driver.tasks {
		task.releaseEntry()
		task.releaseACK()
	}
	driver.mu.Unlock()
	joined := make(chan struct{})
	go func() { driver.workers.Wait(); close(joined) }()
	drainWait(t, joined, "pure callback fixture failed to join its original Go workers")
}

func TestHostCloseDrainsActualRunningCallbackAfterOrdinaryCallerCancellation(t *testing.T) {
	host, caller, driver := newDrainCaller(t)
	ctx, cancel := context.WithCancel(context.Background())
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	open := func() { releaseOnce.Do(func() { close(release) }) }
	callerResult, callerExit := make(chan error, 1), make(chan struct{})
	closeResult, closeExit := make(chan error, 1), make(chan struct{})
	closeStarted := false
	defer func() {
		cancel()
		open()
		drainWait(t, callerExit, "ordinary caller did not retain cancellation semantics")
		drainFinishWorkers(t, driver)
		if closeStarted {
			drainWait(t, closeExit, "Host.Close fixture did not finish after acknowledgment")
		}
	}()
	go func() {
		defer close(callerExit)
		callerResult <- host.WithNativeCaller(ctx, caller, func(NativeView) error {
			close(entered)
			<-release
			return errors.New("operation-local native failure")
		})
	}()
	task := drainAccepted(t, driver)
	task.releaseEntry()
	drainWait(t, entered, "callback did not enter")
	cancel()
	select {
	case err := <-callerResult:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ordinary cancellation changed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ordinary caller was changed to joined wait")
	}
	closeStarted = true
	go func() { defer close(closeExit); closeResult <- host.Close(context.Background()) }()
	drainClosePending(t, closeResult, driver, "fn still running")
	open()
	drainWait(t, task.fnReturned, "callback fn did not return")
	drainClosePending(t, closeResult, driver, "fn returned but dispatcher has not acknowledged")
	task.releaseACK()
	drainWait(t, task.acknowledged, "dispatcher acknowledgment missing")
	select {
	case err := <-closeResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("actual callback ACK did not release Host.Close")
	}
	if driver.closes.Load() != 1 {
		t.Fatalf("native close count=%d want1", driver.closes.Load())
	}
}

func TestHostCloseCanceledQueuedCallbackRequiresActualPreEntryRejection(t *testing.T) {
	host, caller, driver := newDrainCaller(t)
	ctx, cancel := context.WithCancel(context.Background())
	var effects atomic.Int32
	callerExit := make(chan struct{})
	closeResult, closeExit := make(chan error, 1), make(chan struct{})
	closeStarted := false
	defer func() {
		cancel()
		drainWait(t, callerExit, "queued ordinary caller did not return")
		drainFinishWorkers(t, driver)
		if closeStarted {
			drainWait(t, closeExit, "queued close did not finish")
		}
	}()
	go func() {
		defer close(callerExit)
		_ = host.WithNativeCaller(ctx, caller, func(NativeView) error { effects.Add(1); return nil })
	}()
	task := drainAccepted(t, driver)
	cancel()
	drainWait(t, callerExit, "queued caller cancellation did not return")
	closeStarted = true
	go func() { defer close(closeExit); closeResult <- host.Close(context.Background()) }()
	drainClosePending(t, closeResult, driver, "queued original dispatcher has not rejected")
	task.releaseEntry()
	drainWait(t, task.fnReturned, "actual pre-entry rejection did not run")
	if effects.Load() != 0 {
		t.Fatal("canceled queued callback performed native effect")
	}
	drainClosePending(t, closeResult, driver, "pre-entry rejection lacks final ACK")
	task.releaseACK()
	select {
	case err := <-closeResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("rejection ACK did not complete Host.Close")
	}
}

func TestHostCloseDeadlineDoesNotRetireCallbackAndRetryWaitsSameACK(t *testing.T) {
	host, caller, driver := newDrainCaller(t)
	ctx, cancel := context.WithCancel(context.Background())
	callerExit := make(chan struct{})
	retryResult, retryExit := make(chan error, 1), make(chan struct{})
	retryStarted := false
	defer func() {
		cancel()
		drainWait(t, callerExit, "ordinary caller did not cancel")
		drainFinishWorkers(t, driver)
		if retryStarted {
			drainWait(t, retryExit, "retry did not finish")
		}
	}()
	go func() {
		defer close(callerExit)
		_ = host.WithNativeCaller(ctx, caller, func(NativeView) error { return nil })
	}()
	task := drainAccepted(t, driver)
	cancel()
	drainWait(t, callerExit, "ordinary cancellation missing")
	closeCtx, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if err := host.Close(closeCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unjoined Close deadline falsely succeeded: %v", err)
	}
	if driver.closes.Load() != 0 {
		t.Fatal("deadline released native driver before callback ACK")
	}
	retryStarted = true
	go func() { defer close(retryExit); retryResult <- host.Close(context.Background()) }()
	drainClosePending(t, retryResult, driver, "retry must retain same callback")
	task.releaseEntry()
	task.releaseACK()
	select {
	case err := <-retryResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("retry did not observe same actual dispatch ACK")
	}
	if driver.dispatches.Load() != 1 || driver.closes.Load() != 1 {
		t.Fatalf("unexpected redispatch/close: %d/%d", driver.dispatches.Load(), driver.closes.Load())
	}
}

func TestHostCloseCountsAllAcceptedAndFencesNewAdmissionBeforeACK(t *testing.T) {
	host, caller, driver := newDrainCaller(t)
	ctx, cancel := context.WithCancel(context.Background())
	callerExits := []chan struct{}{make(chan struct{}), make(chan struct{})}
	closeResult, closeExit := make(chan error, 1), make(chan struct{})
	closeStarted := false
	defer func() {
		cancel()
		for _, done := range callerExits {
			drainWait(t, done, "accepted caller did not cancel")
		}
		drainFinishWorkers(t, driver)
		if closeStarted {
			drainWait(t, closeExit, "counted callback close did not finish")
		}
	}()
	for _, done := range callerExits {
		go func(done chan struct{}) {
			defer close(done)
			_ = host.WithNativeCaller(ctx, caller, func(NativeView) error { return nil })
		}(done)
	}
	first, second := drainAccepted(t, driver), drainAccepted(t, driver)
	cancel()
	for _, done := range callerExits {
		drainWait(t, done, "ordinary cancellation missing")
	}
	closeStarted = true
	go func() { defer close(closeExit); closeResult <- host.Close(context.Background()) }()
	drainClosePending(t, closeResult, driver, "two accepted dispatches")
	if err := host.WithNativeCaller(context.Background(), caller, func(NativeView) error { t.Error("closed Host admitted another effect"); return nil }); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("new native admission after Close: %v", err)
	}
	first.releaseEntry()
	first.releaseACK()
	drainWait(t, first.acknowledged, "first original callback did not acknowledge")
	drainClosePending(t, closeResult, driver, "second callback still unacknowledged")
	second.releaseEntry()
	second.releaseACK()
	select {
	case err := <-closeResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("all actual acknowledgments did not finish Close")
	}
	if driver.dispatches.Load() != 2 || driver.closes.Load() != 1 {
		t.Fatalf("admission fence/count wrong: %d/%d", driver.dispatches.Load(), driver.closes.Load())
	}
}
