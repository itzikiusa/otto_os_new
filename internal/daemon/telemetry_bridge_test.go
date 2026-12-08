package daemon

import (
	"context"
	"otto/internal/hostreceipt"
	"sync/atomic"
	"testing"
)

type telemetryBridgeRegistration struct {
	entered, release chan struct{}
	joined           atomic.Bool
}

func (r *telemetryBridgeRegistration) Close(context.Context) error {
	if r.entered != nil {
		close(r.entered)
	}
	if r.release != nil {
		<-r.release
	}
	r.joined.Store(true)
	return nil
}
func (r *telemetryBridgeRegistration) ShutdownComplete() bool { return r.joined.Load() }
func TestTelemetryBridgeRequiresPublishedNativeLifetimeAndExactInspector(t *testing.T) {
	var missing *Server
	if _, e := missing.TelemetryInspector(); e == nil {
		t.Fatal("nil server offered inspector")
	}
	f := newTelemetryHostFixture(t)
	ready := make(chan struct{})
	s := &Server{ready: ready, telemetry: f.runtime, options: BootOptions{NativeTelemetry: true}}
	if _, e := s.TelemetryInspector(); e == nil {
		t.Fatal("unready server offered inspector")
	}
	close(ready)
	got, e := s.TelemetryInspector()
	if e != nil || got != f.runtime.inspector {
		t.Fatal("replaced actualinspector", e)
	}
	if owner, err := s.RegisterTelemetryHost(context.Background(), &hostreceipt.Receipt{}); err == nil || owner != nil {
		t.Fatal("forged receipt registered or nil registration became a phantom owner", owner, err)
	}
	s.options.NativeTelemetry = false
	if _, e = s.TelemetryInspector(); e == nil {
		t.Fatal("headless server claimed native host")
	}
	s.options.NativeTelemetry = true
	s.mu.Lock()
	s.telemetry = nil
	s.mu.Unlock()
	if _, e = s.TelemetryInspector(); e == nil {
		t.Fatal("oldservice exposed after unpublish")
	}
}
func TestTelemetryBridgeStalePublicationJoinsBeforeReturningWithoutServerLock(t *testing.T) {
	f := newTelemetryHostFixture(t)
	s := &Server{}
	r := &telemetryBridgeRegistration{entered: make(chan struct{}), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		registration, e := s.publishTelemetryRegistration(context.Background(), f.runtime, r, nil)
		if registration != nil {
			t.Error("stale registration exposed")
		}
		done <- e
	}()
	<-r.entered
	s.mu.Lock()
	s.mu.Unlock()
	select {
	case <-done:
		close(r.release)
		t.Fatal("stale ownership returned unjoined")
	default:
	}
	close(r.release)
	if e := <-done; e == nil || !r.ShutdownComplete() {
		t.Fatal("stale source lifetime not refused/joined", e)
	}
}

type telemetryBridgeUnjoined struct{}

func (*telemetryBridgeUnjoined) Close(context.Context) error { return context.DeadlineExceeded }
func (*telemetryBridgeUnjoined) ShutdownComplete() bool      { return false }
func TestTelemetryBridgePreservesUnjoinedPartialStaleOwner(t *testing.T) {
	f := newTelemetryHostFixture(t)
	s := &Server{}
	r := &telemetryBridgeUnjoined{}
	owner, e := s.publishTelemetryRegistration(context.Background(), f.runtime, r, nil)
	if e == nil || owner != r {
		t.Fatal("nonjoined stale owner was lost", owner, e)
	}
}
