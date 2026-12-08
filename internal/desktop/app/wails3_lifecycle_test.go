package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeQuitVetoesFirstAndRepeatedRequestsUntilJoinedAndReleased(t *testing.T) {
	joined := make(chan struct{})
	started := make(chan struct{})
	finalized := make(chan struct{})
	var calls, fences atomic.Int32
	gate := newNativeQuitGate(func() { fences.Add(1) }, func() error { calls.Add(1); close(started); <-joined; return nil }, func() { close(finalized) })
	if gate.ShouldQuit() {
		t.Fatal("first quit must veto")
	}
	<-started
	for range 10 {
		if gate.ShouldQuit() {
			t.Fatal("quit accepted before joins")
		}
	}
	if fences.Load() != 1 || calls.Load() != 1 {
		t.Fatal("multiple shutdown owners")
	}
	select {
	case <-finalized:
		t.Fatal("final quit before drain")
	default:
	}
	close(joined)
	select {
	case <-finalized:
	case <-time.After(time.Second):
		t.Fatal("final quit missing")
	}
	if !gate.ShouldQuit() || gate.ShutdownError() != nil {
		t.Fatal("fully joined exit refused")
	}
}
func TestNativeQuitFailureRetainsCustodyAndDoesNotFinalize(t *testing.T) {
	failed := errors.New("original child not joined")
	var finals atomic.Int32
	gate := newNativeQuitGate(nil, func() error { return failed }, func() { finals.Add(1) })
	if gate.ShouldQuit() {
		t.Fatal("first quit accepted")
	}
	<-gate.Done()
	if !errors.Is(gate.ShutdownError(), failed) || gate.ShouldQuit() || finals.Load() != 0 {
		t.Fatal("failure released native custody")
	}
}
func TestNativeOnShutdownCheckNeverWaitsOnMainThread(t *testing.T) {
	join := make(chan struct{})
	gate := newNativeQuitGate(nil, func() error { <-join; return nil }, func() {})
	gate.ShouldQuit()
	checked := make(chan error, 1)
	go func() { checked <- gate.ShutdownError() }()
	select {
	case err := <-checked:
		if err == nil {
			t.Fatal("unfinished shutdown accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("main shutdown check waited on worker")
	}
	close(join)
	<-gate.Done()
}
func TestNativePrimaryRetirementNeedsActualCloseAndSuccessfulOwnerRelease(t *testing.T) {
	p := newNativePrimaryRetirement()
	var releases atomic.Int32
	if err := p.Publish(func() bool { releases.Add(1); return true }); err != nil {
		t.Fatal(err)
	}
	request := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- p.Retire(context.Background(), func() { close(request) }) }()
	<-request
	select {
	case <-done:
		t.Fatal("close request mistaken for native close proof")
	default:
	}
	p.Closed()
	p.Closed()
	if err := <-done; err != nil || releases.Load() != 1 {
		t.Fatal("close/release not joined exactly once", err)
	}
}
func TestNativePrimaryRefusedReleaseBlocksRetirement(t *testing.T) {
	p := newNativePrimaryRetirement()
	if err := p.Publish(func() bool { return false }); err != nil {
		t.Fatal(err)
	}
	p.Closed()
	if err := p.Retire(context.Background(), func() { t.Fatal("already closed requested twice") }); err == nil {
		t.Fatal("refused release accepted")
	}
}
func TestNativePrimaryCancellationDoesNotForgeCloseProof(t *testing.T) {
	p := newNativePrimaryRetirement()
	var released atomic.Bool
	if err := p.Publish(func() bool { released.Store(true); return true }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Retire(ctx, func() { t.Fatal("canceled close dispatched") }); !errors.Is(err, context.Canceled) || released.Load() {
		t.Fatal("canceled wait released custody")
	}
	p.Closed()
	if !released.Load() {
		t.Fatal("later actual close lost owner")
	}
}
func TestNativePrimaryNeverPublishedNeedsNoBorrowerRetirement(t *testing.T) {
	p := newNativePrimaryRetirement()
	if err := p.Retire(context.Background(), func() { t.Fatal("unpublished primary closed") }); err != nil {
		t.Fatal(err)
	}
	if err := p.Publish(nil); err == nil {
		t.Fatal("missing lifetime capability accepted")
	}
}
func TestNativeProfileReleaseFailureVetoesFinalQuit(t *testing.T) {
	var closes, finals atomic.Int32
	lease := &continuityProfileLease{closeProfile: func() error { closes.Add(1); return errors.New("profile close failed") }}
	lease.started.Store(true)
	gate := newNativeQuitGate(nil, func() error { lease.retired.Store(true); return lease.release() }, func() { finals.Add(1) })
	gate.ShouldQuit()
	<-gate.Done()
	if gate.ShutdownError() == nil || finals.Load() != 0 || closes.Load() != 1 {
		t.Fatal("profile failure allowed final native quit")
	}
	retainedContinuityLeases.Delete(lease)
}
