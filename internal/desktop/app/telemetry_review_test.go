package app

import (
	"context"
	"errors"
	"otto/internal/desktop/nativebridge"
	"otto/internal/hostreceipt"
	"otto/internal/processidentity"
	"sync/atomic"
	"testing"
)

type reviewPartialTelemetryDaemon struct {
	*testDaemon
	inspector    *processidentity.Inspector
	registration hostreceipt.Registration
}

func (d *reviewPartialTelemetryDaemon) TelemetryInspector() (*processidentity.Inspector, error) {
	return d.inspector, nil
}
func (d *reviewPartialTelemetryDaemon) RegisterTelemetryHost(context.Context, *hostreceipt.Receipt) (hostreceipt.Registration, error) {
	return d.registration, nil
}

// This is a synthetic ownership contract test, not native receipt/capture
// evidence. The real App.Run/TelemetryLifecycle drive the partial owner returned
// by the injected daemon boundary; no Cocoa, process or native call executes.
func TestReviewAppDoesNotTearDownDaemonBeforePartialTelemetryOwnerJoins(t *testing.T) {
	inspector, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	registration := &retryTelemetryRegistration{}
	daemon := &reviewPartialTelemetryDaemon{testDaemon: newTestDaemon(), inspector: inspector, registration: registration}
	var tornDownBeforeJoin atomic.Bool
	daemon.run = func(ctx context.Context) error {
		<-ctx.Done()
		tornDownBeforeJoin.Store(!registration.ShutdownComplete())
		return nil
	}
	daemon.announce()
	shell := testShell{run: func(ctx context.Context, boot Boot) error {
		boot.Telemetry.capture = func(context.Context, *nativebridge.Host, *processidentity.Inspector, hostreceipt.Mode) (*hostreceipt.Receipt, error) {
			return &hostreceipt.Receipt{}, nil
		}
		return boot.Telemetry.Start(ctx, nil, hostreceipt.Development)
	}}
	err := Run(context.Background(), Options{Daemon: daemon, Shell: shell, Assets: testAssets, NativeTelemetry: true})
	if tornDownBeforeJoin.Load() {
		t.Errorf("owned daemon was torn down while accepted telemetry registration was unjoined; attempts=%d err=%v", registration.attempts.Load(), err)
	}
	if !registration.ShutdownComplete() {
		t.Error("App.Run returned without joining or returning a retained telemetry owner")
	}
	// The historical diagnostic remains visible even when actual ownership joins.
	if err == nil || !errors.Is(err, registration.finalErr) && registration.finalErr != nil {
		t.Error("cleanup diagnostic lost", err)
	}
}

func TestReviewAppCancellationPreservesJoinedTelemetryCleanupDiagnostic(t *testing.T) {
	inspector, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	cleanupErr := errors.New("owned joined telemetry I/O diagnostic")
	registration := &telemetryRegistrationFixture{err: cleanupErr}
	daemon := &reviewPartialTelemetryDaemon{testDaemon: newTestDaemon(), inspector: inspector, registration: registration}
	daemon.announce()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shell := testShell{run: func(shellCtx context.Context, boot Boot) error {
		boot.Telemetry.capture = func(context.Context, *nativebridge.Host, *processidentity.Inspector, hostreceipt.Mode) (*hostreceipt.Receipt, error) {
			return &hostreceipt.Receipt{}, nil
		}
		if e := boot.Telemetry.Start(shellCtx, nil, hostreceipt.Development); e != nil {
			return e
		}
		cancel()
		return shellCtx.Err()
	}}
	err := Run(ctx, Options{Daemon: daemon, Shell: shell, Assets: testAssets, NativeTelemetry: true})
	if !errors.Is(err, context.Canceled) {
		t.Fatal("caller cancellation lost", err)
	}
	if !registration.ShutdownComplete() {
		t.Fatal("joined fixture did not close")
	}
	if !errors.Is(err, cleanupErr) {
		t.Fatal("caller cancellation suppressed genuine joined cleanup diagnostic", err)
	}
}

func TestReviewUnexpectedDaemonExitPreservesJoinedTelemetryCleanupDiagnostic(t *testing.T) {
	inspector, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	cleanupErr := errors.New("owned joined cleanup after daemon exit")
	daemonErr := errors.New("owned daemon unexpectedly exited")
	registration := &telemetryRegistrationFixture{err: cleanupErr}
	trigger := make(chan struct{})
	daemon := &reviewPartialTelemetryDaemon{testDaemon: newTestDaemon(), inspector: inspector, registration: registration}
	daemon.announce()
	daemon.run = func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return nil
		case <-trigger:
			return daemonErr
		}
	}
	shell := testShell{run: func(ctx context.Context, boot Boot) error {
		boot.Telemetry.capture = func(context.Context, *nativebridge.Host, *processidentity.Inspector, hostreceipt.Mode) (*hostreceipt.Receipt, error) {
			return &hostreceipt.Receipt{}, nil
		}
		if e := boot.Telemetry.Start(ctx, nil, hostreceipt.Development); e != nil {
			return e
		}
		close(trigger)
		<-ctx.Done()
		return ctx.Err()
	}}
	err := Run(context.Background(), Options{Daemon: daemon, Shell: shell, Assets: testAssets, NativeTelemetry: true})
	if !errors.Is(err, daemonErr) {
		t.Fatal("unexpected daemon failure lost", err)
	}
	if !registration.ShutdownComplete() {
		t.Fatal("joined fixture did not close")
	}
	if !errors.Is(err, cleanupErr) {
		t.Fatal("suppressing induced shell cancellation also discarded genuine joined cleanup diagnostic", err)
	}
}
