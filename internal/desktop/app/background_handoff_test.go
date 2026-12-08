package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/desktop/backgroundstate"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

type backgroundAdopterFixture struct {
	accepted bool
	err      error
}

func (a backgroundAdopterFixture) AdoptPrimaryBackground(context.Context, bridge.EventTarget, nativebridge.PrimaryBackgroundOwner) (bool, error) {
	return a.accepted, a.err
}

type unboundBackgroundSource struct{ watches atomic.Int32 }

func (s *unboundBackgroundSource) Watch(func(bridge.WindowBackgroundState)) (bridge.WindowBackgroundState, func(), error) {
	s.watches.Add(1)
	return bridge.WindowBackgroundState{}, nil, errors.New("unbound source must never be entered")
}

type handoffOwnerFixture struct {
	closes  atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (*handoffOwnerFixture) Bind(context.Context, bridge.EventTarget) error { return nil }
func (*handoffOwnerFixture) Revoke(bridge.EventTarget)                      {}
func (*handoffOwnerFixture) Snapshot(bridge.EventTarget) (bridge.WindowBackgroundState, error) {
	return bridge.WindowBackgroundState{}, bridge.ErrUnavailable
}
func (o *handoffOwnerFixture) Close(context.Context) error {
	o.closes.Add(1)
	if o.entered != nil {
		close(o.entered)
	}
	if o.release != nil {
		<-o.release
	}
	return nil
}

func TestBackgroundHandoffRejectedRealWorkerJoinsWithoutNativeWatch(t *testing.T) {
	source := &unboundBackgroundSource{}
	owner := backgroundstate.New(source, func(context.Context, bridge.EventTarget, bridge.WindowBackgroundState) error { return nil })
	defer owner.Close(context.Background())
	failure := bridge.ErrUnauthorized
	result := make(chan error, 1)
	go func() {
		result <- handoffPrimaryBackground(context.Background(), backgroundAdopterFixture{err: failure}, bridge.EventTarget{ViewID: 1, Generation: 1}, owner, nil)
	}()
	select {
	case err := <-result:
		if !errors.Is(err, failure) {
			t.Fatalf("rejection hidden: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("never-bound worker join waited for native/AppKit work")
	}
	if source.watches.Load() != 0 {
		t.Fatal("rejected worker borrowed a native observer")
	}
	if err := owner.Bind(context.Background(), bridge.EventTarget{ViewID: 1, Generation: 1}); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatalf("handoff returned with rejected worker still open: %v", err)
	}
	if err := owner.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestBackgroundHandoffWaitsForRejectedOwnerJoinBeforeReturning(t *testing.T) {
	owner := &handoffOwnerFixture{entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(owner.release) }) }
	defer release()
	failure := context.Canceled
	result := make(chan error, 1)
	go func() {
		result <- handoffPrimaryBackground(context.Background(), backgroundAdopterFixture{err: failure}, bridge.EventTarget{ViewID: 1, Generation: 1}, owner, nil)
	}()
	select {
	case <-owner.entered:
	case <-time.After(time.Second):
		t.Fatal("rejected worker cleanup not entered")
	}
	select {
	case err := <-result:
		t.Fatalf("handoff detached cleanup before join: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	release()
	select {
	case err := <-result:
		if !errors.Is(err, failure) {
			t.Fatalf("canceled startup error hidden: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("handoff never joined")
	}
	if owner.closes.Load() != 1 {
		t.Fatal("rejected owner was not joined exactly once")
	}
}

func TestBackgroundHandoffAcceptedBindFailureAllowsBootAndPreservesHostOwner(t *testing.T) {
	owner := &handoffOwnerFixture{}
	failure := errors.New("first native background snapshot unavailable")
	var diagnostic error
	err := handoffPrimaryBackground(context.Background(), backgroundAdopterFixture{accepted: true, err: failure}, bridge.EventTarget{ViewID: 1, Generation: 1}, owner, func(err error) { diagnostic = err })
	if err != nil {
		t.Fatalf("optional background failure aborted existing native app startup: %v", err)
	}
	if !errors.Is(diagnostic, failure) {
		t.Fatalf("accepted unavailable background lost diagnostic: %v", diagnostic)
	}
	if owner.closes.Load() != 0 {
		t.Fatal("caller closed Host-owned failed bind and prevented retry")
	}
}
