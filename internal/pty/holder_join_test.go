//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestOwnedHolderJoinRequiresOriginalNativeWaitDespiteSessionExit(t *testing.T) {
	childDone := make(chan struct{})
	sessionDone := make(chan struct{})
	close(sessionDone)
	h := &Handle{state: &processState{holderDone: childDone, waited: sessionDone, code: 0}}
	if code, err := h.Wait(context.Background()); err != nil || code != 0 {
		t.Fatal("synthetic session exit", code, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	owned, err := h.WaitHolderShutdown(ctx)
	if !owned || !errors.Is(err, context.Canceled) {
		t.Fatalf("session exit incorrectly substituted for native holder Wait: owned=%v err=%v", owned, err)
	}
	if h.HolderChildDone() != childDone {
		t.Fatal("original native completion capability changed")
	}
	close(childDone)
	owned, err = h.WaitHolderShutdown(context.Background())
	if !owned || err != nil {
		t.Fatal("native holder completion not joined", owned, err)
	}
}

func TestOwnedHolderJoinNeverSubstitutesSocketObservation(t *testing.T) {
	childDone := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	observe := func(context.Context) error { calls++; return nil }
	owned, err := waitHolderShutdown(ctx, childDone, observe)
	if !owned || !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatalf("socket absence bypassed exact child Wait: owned=%v err=%v observations=%d", owned, err, calls)
	}
	close(childDone)
	owned, err = waitHolderShutdown(context.Background(), childDone, observe)
	if !owned || err != nil || calls != 0 {
		t.Fatal("native completion consumed observer", owned, err, calls)
	}
}

func TestAdoptedHolderObservationNeverClaimsOriginalChildJoin(t *testing.T) {
	marker := errors.New("synthetic observation incomplete")
	calls := 0
	ctx := context.WithValue(context.Background(), struct{}{}, "owned fixture context")
	owned, err := waitHolderShutdown(ctx, nil, func(got context.Context) error {
		calls++
		if got != ctx {
			t.Fatal("observation lost caller context")
		}
		return marker
	})
	if owned || !errors.Is(err, marker) || calls != 1 {
		t.Fatal("adoption manufactured original child authority", owned, err, calls)
	}
	owned, err = waitHolderShutdown(ctx, nil, func(context.Context) error { return nil })
	if owned || err != nil {
		t.Fatal("successful socket observation was called a native join", owned, err)
	}
}

func TestExplicitHolderShutdownPreservesDetachedLiveIncarnation(t *testing.T) {
	childDone := make(chan struct{})
	h := &Handle{state: &processState{holderDone: childDone}}
	conn := &heldConn{state: h.state}
	h.state.held = conn
	h.Detach()
	if h.ReleaseHolderForShutdown() {
		t.Fatal("persistent detached holder was selected for shutdown")
	}
	if conn.killRequested.Load() || conn.releaseRequested.Load() || conn.closed.Load() {
		t.Fatal("detached holder received kill/release/close")
	}
	select {
	case <-childDone:
		t.Fatal("detachment manufactured native completion")
	default:
	}
	if h.HolderChildDone() != childDone {
		t.Fatal("detachment discarded late native Wait capability")
	}
}

func TestFailedHolderLaunchRetainsWaitUntilOwnedCleanupCompletes(t *testing.T) {
	childDone := make(chan struct{})
	order := []string{}
	marker := errors.New("synthetic already-exited child or closed reader")
	joinFailedHolderWait(childDone, func() error {
		order = append(order, "kill-original-child")
		return marker
	}, func() error {
		order = append(order, "close-readiness-pipe")
		close(childDone)
		return marker
	})
	if len(order) != 2 || order[0] != "kill-original-child" || order[1] != "close-readiness-pipe" {
		t.Fatal("failure cleanup lost original ownership/order", order)
	}
	select {
	case <-childDone:
	default:
		t.Fatal("failed launch returned before retained native completion")
	}
}

func TestFailedHolderLaunchCannotReturnWhileOriginalWaitIsLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		childDone := make(chan struct{})
		readerClosed := make(chan struct{})
		returned := make(chan struct{})
		released := false
		defer func() {
			if !released {
				close(childDone)
			}
		}()
		go func() {
			joinFailedHolderWait(childDone, func() error { return nil }, func() error {
				close(readerClosed)
				return nil
			})
			close(returned)
		}()
		synctest.Wait()
		select {
		case <-readerClosed:
		default:
			t.Fatal("failed-launch cleanup did not close its readiness pipe")
		}
		select {
		case <-returned:
			t.Fatal("failed launch published fallback before original native Wait completed")
		default:
		}
		close(childDone)
		released = true
		synctest.Wait()
		select {
		case <-returned:
		default:
			t.Fatal("failed launch did not finish after original native Wait completed")
		}
	})
}
