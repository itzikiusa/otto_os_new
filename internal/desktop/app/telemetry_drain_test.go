package app

import (
	"context"
	"errors"
	"otto/internal/desktop/nativebridge"
	"otto/internal/hostreceipt"
	"otto/internal/processidentity"
	"sync/atomic"
	"testing"
	"time"
)

func TestTelemetryDrainJoinsRetryAndPreservesInitialAndTerminalDiagnostics(t *testing.T) {
	terminal := errors.New("terminal joined diagnostic")
	r := &retryTelemetryRegistration{finalErr: terminal}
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
	e = l.Drain(context.Background())
	if e == nil || !errors.Is(e, terminal) || !l.ShutdownComplete() || r.attempts.Load() != 2 {
		t.Fatal("owned drain lost retry/diagnostic", e, r.attempts.Load())
	}
	if e = l.Drain(context.Background()); e != nil {
		t.Fatal("historical diagnostic repeated", e)
	}
}

type telemetryDrainPending struct {
	attempts atomic.Int32
	allow    atomic.Bool
	joined   atomic.Bool
	err      error
}

func (r *telemetryDrainPending) Close(context.Context) error {
	r.attempts.Add(1)
	if !r.allow.Load() {
		return r.err
	}
	r.joined.Store(true)
	return nil
}
func (r *telemetryDrainPending) ShutdownComplete() bool { return r.joined.Load() }
func TestTelemetryDrainCancellationRetainsOwnerAndBacksOff(t *testing.T) {
	pending := errors.New("unjoined cleanup")
	r := &telemetryDrainPending{err: pending}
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
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Millisecond)
	defer cancel()
	e = l.Drain(ctx)
	if !errors.Is(e, context.DeadlineExceeded) || !errors.Is(e, pending) || l.ShutdownComplete() {
		t.Fatal("canceled drain lost owned pending state", e)
	}
	if n := r.attempts.Load(); n < 1 || n > 5 {
		t.Fatal("unjoined retries busy-spin", n)
	}
	r.allow.Store(true)
	if e = l.Drain(context.Background()); e != nil || !l.ShutdownComplete() {
		t.Fatal("retained owner could not finish", e)
	}
}
