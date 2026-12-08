package app

import (
	"context"
	"errors"
	"otto/internal/desktop/nativebridge"
	"otto/internal/hostreceipt"
	"otto/internal/processidentity"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type telemetryDaemonFixture struct {
	inspector    *processidentity.Inspector
	calls        atomic.Int32
	registration hostreceipt.Registration
	err          error
}

func (d *telemetryDaemonFixture) TelemetryInspector() (*processidentity.Inspector, error) {
	return d.inspector, nil
}
func (d *telemetryDaemonFixture) RegisterTelemetryHost(context.Context, *hostreceipt.Receipt) (hostreceipt.Registration, error) {
	d.calls.Add(1)
	return d.registration, d.err
}

type telemetryRegistrationFixture struct {
	release    chan struct{}
	joined     atomic.Bool
	closeCalls atomic.Int32
	err        error
}

func (r *telemetryRegistrationFixture) Close(context.Context) error {
	r.closeCalls.Add(1)
	if r.release != nil {
		<-r.release
	}
	r.joined.Store(true)
	return r.err
}
func (r *telemetryRegistrationFixture) ShutdownComplete() bool { return r.joined.Load() }
func telemetryLifecycleFixture(t *testing.T, d *telemetryDaemonFixture, capture telemetryCapture) (*TelemetryLifecycle, error) {
	t.Helper()
	i, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	d.inspector = i
	return newTelemetryLifecycle(context.Background(), d, capture)
}
func TestTelemetryLifecycleCloseOwnsBlockedCaptureAndRejectsLateRegistration(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	d := &telemetryDaemonFixture{}
	l, e := telemetryLifecycleFixture(t, d, func(context.Context, *nativebridge.Host, *processidentity.Inspector, hostreceipt.Mode) (*hostreceipt.Receipt, error) {
		close(entered)
		<-release
		return &hostreceipt.Receipt{}, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- l.Start(context.Background(), nil, hostreceipt.Development) }()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e = l.Close(ctx); e == nil || l.ShutdownComplete() {
		close(release)
		t.Fatal("unjoined native callback lost", e)
	}
	close(release)
	if e = <-done; e == nil {
		t.Fatal("late canceled capture reported success")
	}
	if e = l.Close(context.Background()); e != nil || !l.ShutdownComplete() {
		t.Fatal(e)
	}
	if d.calls.Load() != 0 {
		t.Fatal("late capture registered after cancellation")
	}
}
func TestTelemetryLifecycleRetainsPartialRegistrationAndJoinedDiagnostic(t *testing.T) {
	r := &telemetryRegistrationFixture{release: make(chan struct{}), err: errors.New("joined diagnostic")}
	d := &telemetryDaemonFixture{registration: r, err: errors.New("partial publication")}
	l, e := telemetryLifecycleFixture(t, d, func(context.Context, *nativebridge.Host, *processidentity.Inspector, hostreceipt.Mode) (*hostreceipt.Receipt, error) {
		return &hostreceipt.Receipt{}, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	if e = l.Start(context.Background(), nil, hostreceipt.Development); e == nil {
		t.Fatal("partial error hidden")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e = l.Close(ctx); e == nil || l.ShutdownComplete() {
		close(r.release)
		t.Fatal("registration ownership lost", e)
	}
	close(r.release)
	if e = l.Close(context.Background()); e == nil || !l.ShutdownComplete() {
		t.Fatal("joined diagnostic/receipt lost", e)
	}
	if e = l.Close(context.Background()); e != nil {
		t.Fatal("joined diagnostic repeated", e)
	}
	if e = l.Start(context.Background(), nil, hostreceipt.Development); e == nil {
		t.Fatal("closed lifecycle admitted callback")
	}
}
func TestTelemetryLifecycleAdmitsOneCallbackWithoutHoldingLocks(t *testing.T) {
	r := &telemetryRegistrationFixture{}
	d := &telemetryDaemonFixture{registration: r}
	var captures atomic.Int32
	var l *TelemetryLifecycle
	var e error
	l, e = telemetryLifecycleFixture(t, d, func(context.Context, *nativebridge.Host, *processidentity.Inspector, hostreceipt.Mode) (*hostreceipt.Receipt, error) {
		captures.Add(1)
		l.mu.Lock()
		l.mu.Unlock()
		return &hostreceipt.Receipt{}, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for n := 0; n < 8; n++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = l.Start(context.Background(), nil, hostreceipt.Development) }()
	}
	wg.Wait()
	if captures.Load() != 1 || d.calls.Load() != 1 {
		t.Fatal(captures.Load(), d.calls.Load())
	}
	if e = l.Close(context.Background()); e != nil || !l.ShutdownComplete() {
		t.Fatal(e)
	}
}

type retryTelemetryRegistration struct {
	finalErr error
	attempts atomic.Int32
	joined   atomic.Bool
}

func (r *retryTelemetryRegistration) Close(context.Context) error {
	if r.attempts.Add(1) == 1 {
		return errors.New("ownership pending")
	}
	r.joined.Store(true)
	return r.finalErr
}
func (r *retryTelemetryRegistration) ShutdownComplete() bool { return r.joined.Load() }
func TestTelemetryLifecycleRetriesUnjoinedRegistrationWithoutRecapture(t *testing.T) {
	r := &retryTelemetryRegistration{}
	d := &telemetryDaemonFixture{registration: r}
	var captures atomic.Int32
	l, e := telemetryLifecycleFixture(t, d, func(context.Context, *nativebridge.Host, *processidentity.Inspector, hostreceipt.Mode) (*hostreceipt.Receipt, error) {
		captures.Add(1)
		return &hostreceipt.Receipt{}, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	if e = l.Start(context.Background(), nil, hostreceipt.Development); e != nil {
		t.Fatal(e)
	}
	if e = l.Close(context.Background()); e == nil || l.ShutdownComplete() {
		t.Fatal("unjoined owner discarded", e)
	}
	if e = l.Close(context.Background()); e != nil || !l.ShutdownComplete() {
		t.Fatal("retained close could not retry", e)
	}
	if captures.Load() != 1 || r.attempts.Load() != 2 {
		t.Fatal(captures.Load(), r.attempts.Load())
	}
}

func TestTelemetryLifecycleRetrySurfacesNewJoinedDiagnostic(t *testing.T) {
	r := &retryTelemetryRegistration{finalErr: errors.New("joined I/O diagnostic")}
	d := &telemetryDaemonFixture{registration: r}
	l, e := telemetryLifecycleFixture(t, d, func(context.Context, *nativebridge.Host, *processidentity.Inspector, hostreceipt.Mode) (*hostreceipt.Receipt, error) {
		return &hostreceipt.Receipt{}, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	if e = l.Start(context.Background(), nil, hostreceipt.Development); e != nil {
		t.Fatal(e)
	}
	if e = l.Close(context.Background()); e == nil || l.ShutdownComplete() {
		t.Fatal(e)
	}
	if e = l.Close(context.Background()); !errors.Is(e, r.finalErr) || !l.ShutdownComplete() {
		t.Fatal("new joined diagnostic hidden", e)
	}
	if e = l.Close(context.Background()); e != nil {
		t.Fatal("joined diagnostic repeated", e)
	}
}
