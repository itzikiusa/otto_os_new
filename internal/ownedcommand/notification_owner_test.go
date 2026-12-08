package ownedcommand

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestExitNotificationExecutorCloseRetainsOriginalObserverAndCaptures(t *testing.T) {
	e, releaseStop, enteredStop, waits, paths := blockedCaptureFixture(t)
	releaseNotice := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(releaseNotice) })
	var observers atomic.Int32
	n := NewExitNotification(func() error { observers.Add(1); <-releaseNotice; return nil })
	e.mu.Lock()
	var lease *capture
	for c := range e.leases {
		lease = c
	}
	lease.notification = n
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.Close(ctx) }()
	<-enteredStop
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("caller deadline released capture", err)
		}
	}
	e.mu.Lock()
	retained := len(e.leases) == 1 && lease.notification == n
	attempt := e.closeAttempt
	e.mu.Unlock()
	if !retained || waits.Load() != 0 {
		t.Fatal("deadline dropped/reaped original observer", retained, waits.Load())
	}
	close(releaseStop)
	time.Sleep(10 * time.Millisecond)
	select {
	case <-attempt.done:
		t.Fatal("group cleanup skipped original observer join")
	default:
	}
	if waits.Load() != 0 {
		t.Fatal("Wait ran before native observer joined")
	}
	once.Do(func() { close(releaseNotice) })
	if err := e.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if observers.Load() != 1 || waits.Load() != 1 {
		t.Fatal(observers.Load(), waits.Load())
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("joined capture retained", err)
		}
	}
}
func TestExitNotificationFreshFinalECHILDAndPermanentErrorNeverSpin(t *testing.T) {
	for _, lost := range []bool{true, false} {
		var starts, stops, waits atomic.Int32
		n := NewExitNotification(func() error {
			starts.Add(1)
			if lost {
				return nil
			}
			return syscall.EIO
		})
		<-n.Done()
		e := WaitWithNotification(context.Background(), n, func() (bool, error) {
			if lost {
				return false, syscall.ECHILD
			}
			return true, nil
		}, func() error { stops.Add(1); return nil }, func() error { waits.Add(1); return nil })
		if lost {
			var unknown OwnershipError
			if !errors.As(e, &unknown) || waits.Load() != 0 {
				t.Fatal("fresh ECHILD allowed reap", e)
			}
		} else if !errors.Is(e, syscall.EIO) || waits.Load() != 1 {
			t.Fatal("permanent error was lost or spun", e, waits.Load())
		}
		wantedStops := int32(1)
		if lost {
			wantedStops = 0
		}
		if starts.Load() != 1 || stops.Load() != wantedStops {
			t.Fatal("observer restarted", starts.Load(), stops.Load())
		}
	}
}
func TestExitNotificationCaptureRetryReusesSameObserver(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	var starts, waits atomic.Int32
	var safe, exited atomic.Bool
	n := NewExitNotification(func() error { starts.Add(1); <-release; return nil })
	c := &capture{notification: n, observeFn: func() (bool, error) { return exited.Load(), nil }, stopFn: func() error {
		if !safe.Load() {
			return OwnershipError{errors.New("retirement temporarily unproved")}
		}
		exited.Store(true)
		once.Do(func() { close(release) })
		return nil
	}, waitFn: func() (bool, error) { waits.Add(1); return true, nil }}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var unknown OwnershipError
	if err := c.join(ctx); !errors.As(err, &unknown) || c.isJoined() {
		t.Fatal("failed retirement lost original lease", err)
	}
	if c.notification != n {
		t.Fatal("failed retirement replaced notifier")
	}
	safe.Store(true)
	_ = c.join(ctx)
	if !c.isJoined() || starts.Load() != 1 || waits.Load() != 1 {
		t.Fatal("retry did not join retained original observer", starts.Load(), waits.Load())
	}
}
