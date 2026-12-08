package ownedcommand

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestExitNotificationIdleNeverPollsAndCancellationJoinsObserverBeforeReap(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	var observers, probes, stops, waits atomic.Int32
	var exited atomic.Bool
	n := NewExitNotification(func() error { observers.Add(1); <-release; return nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		done <- WaitWithNotification(ctx, n, func() (bool, error) { probes.Add(1); return exited.Load(), nil }, func() error { stops.Add(1); exited.Store(true); return nil }, func() error { waits.Add(1); return nil })
	}()
	<-started
	time.Sleep(40 * time.Millisecond)
	if probes.Load() != 0 {
		t.Errorf("idle original owner was polled%d times", probes.Load())
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for stops.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if stops.Load() != 1 {
		t.Fatal("context did not select retirement")
	}
	var early error
	returned := false
	select {
	case early = <-done:
		returned = true
		t.Error("waiter reaped/returned before retained native observer joined")
	default:
	}
	if waits.Load() != 0 {
		t.Error("sole Wait ran before observer joined")
	}
	once.Do(func() { close(release) })
	if !returned {
		early = <-done
	}
	if !errors.Is(early, context.Canceled) {
		t.Fatal(early)
	}
	if waits.Load() != 1 || observers.Load() != 1 {
		t.Fatal("original observer/reaper multiplicity", observers.Load(), waits.Load())
	}
}
func TestExitNotificationECHILDNeverAuthorizesSignalOrReap(t *testing.T) {
	n := NewExitNotification(func() error { return syscall.ECHILD })
	<-n.Done()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := WaitWithNotification(ctx, n, func() (bool, error) { t.Error("probe after lost notification ownership"); return false, syscall.ECHILD }, func() error { t.Error("retire after lost notification ownership"); return nil }, func() error { t.Error("reap after ECHILD notification"); return nil })
	var owned OwnershipError
	if !errors.As(e, &owned) || !errors.Is(e, syscall.ECHILD) {
		t.Fatal(e)
	}
}
func TestExitNotificationFailedRetirementRetainsObserverForRetry(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	var observers, waits atomic.Int32
	var exited atomic.Bool
	var safe atomic.Bool
	n := NewExitNotification(func() error { observers.Add(1); <-release; return nil })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stop := func() error {
		if !safe.Load() {
			return OwnershipError{errors.New("group cleanup unproved")}
		}
		exited.Store(true)
		once.Do(func() { close(release) })
		return nil
	}
	probe := func() (bool, error) { return exited.Load(), nil }
	wait := func() error { waits.Add(1); return nil }
	e := WaitWithNotification(ctx, n, probe, stop, wait)
	var unknown OwnershipError
	if !errors.As(e, &unknown) || waits.Load() != 0 {
		t.Fatal("unproved retirement lost original owner", e)
	}
	select {
	case <-n.Done():
		t.Fatal("failed retirement dropped or replaced original observer")
	default:
	}
	safe.Store(true)
	if e := WaitWithNotification(ctx, n, probe, stop, wait); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if observers.Load() != 1 || waits.Load() != 1 {
		t.Fatal(observers.Load(), waits.Load())
	}
}
