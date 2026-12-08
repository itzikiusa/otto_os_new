package ownedtool

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"

	"otto/internal/ownedcommand"
)

func TestQuietOriginalExitNeverSignalsAndWaitsOnlyOnce(t *testing.T) {
	var waits int
	c := &Child{observe: func() (bool, error) { return true, nil }, quiet: func() (bool, error) { return true, nil }, group: func() error { t.Fatal("quiet group signaled"); return nil }, direct: func() error { t.Fatal("quiet child signaled"); return nil }, reap: func() (bool, error) { waits++; return true, nil }}
	if err := c.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Wait(ctx); err != nil || waits != 1 {
		t.Fatal("joined owner signaled/reaped again", err, waits)
	}
}

func TestLostOriginalChildNeverSignalsOrWaitsAndRetainsSameLease(t *testing.T) {
	c := &Child{observe: func() (bool, error) { return false, syscall.ECHILD }, quiet: func() (bool, error) { t.Fatal("quiescence after lost child"); return false, nil }, group: func() error { t.Fatal("lost group signaled"); return nil }, direct: func() error { t.Fatal("lost direct child signaled"); return nil }, reap: func() (bool, error) { t.Fatal("lost child waited"); return false, nil }}
	defer retained.Delete(c)
	if err := c.Wait(context.Background()); !errors.Is(err, syscall.ECHILD) {
		t.Fatal(err)
	}
	if _, ok := retained.Load(c); !ok {
		t.Fatal("original lease forgotten")
	}
}

func TestCancelledOwnershipFencesEverySignalAndRetainsUntilSoleWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var exited bool
	var events []string
	c := &Child{observe: func() (bool, error) { events = append(events, "probe"); return exited, nil }, quiet: func() (bool, error) { return exited, nil }, group: func() error { events = append(events, "group"); return nil }, direct: func() error { events = append(events, "direct"); exited = true; return nil }, reap: func() (bool, error) { events = append(events, "wait"); return true, nil }}
	if err := c.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for i, event := range events {
		if event == "group" || event == "direct" {
			if i == 0 || events[i-1] != "probe" {
				t.Fatal("signal without fresh original child fence", events)
			}
		}
	}
	if len(events) == 0 || events[len(events)-1] != "wait" {
		t.Fatal(events)
	}
	if _, ok := retained.Load(c); ok {
		t.Fatal("joined owner leaked")
	}
}

func TestNotificationJoinPrecedesSoleWaitWithoutTimersOrProcesses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var once sync.Once
		defer once.Do(func() { close(release) })
		var observers, waits atomic.Int32
		n := ownedcommand.NewExitNotification(func() error { observers.Add(1); <-release; return nil })
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c := &Child{notice: n, observe: func() (bool, error) { return true, nil }, quiet: func() (bool, error) { return true, nil }, reap: func() (bool, error) { waits.Add(1); return true, nil }}
		done := make(chan error, 1)
		go func() { done <- c.Wait(ctx) }()
		synctest.Wait()
		if waits.Load() != 0 {
			t.Fatal("reaped before original observer joined")
		}
		select {
		case <-done:
			t.Fatal("forgot pending original observer")
		default:
		}
		once.Do(func() { close(release) })
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.Canceled) || observers.Load() != 1 || waits.Load() != 1 {
			t.Fatal(err, observers.Load(), waits.Load())
		}
	})
}

func TestRetirementFailureRetainsOriginalCallbacksAndRetryDoesNotReplaceOwner(t *testing.T) {
	var safe, exited bool
	var waits int
	failure := errors.New("private retirement failure")
	c := &Child{observe: func() (bool, error) { return exited, nil }, quiet: func() (bool, error) { return exited, nil }, group: func() error {
		if !safe {
			return failure
		}
		return nil
	}, direct: func() error {
		if safe {
			exited = true
		}
		return nil
	}, reap: func() (bool, error) { waits++; return true, nil }}
	defer retained.Delete(c)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Wait(ctx); !errors.Is(err, failure) || waits != 0 {
		t.Fatal(err, waits)
	}
	if _, ok := retained.Load(c); !ok {
		t.Fatal("failed original child forgotten")
	}
	safe = true
	if err := c.Wait(ctx); !errors.Is(err, context.Canceled) || waits != 1 {
		t.Fatal(err, waits)
	}
	if _, ok := retained.Load(c); ok {
		t.Fatal("proved owner retained")
	}
}

func TestNaturalExitPreservesSourceBackgroundGroupWithoutSignals(t *testing.T) {
	c := &Child{observe: func() (bool, error) { return true, nil }, quiet: func() (bool, error) { return false, nil }, group: func() error { t.Fatal("normal background work killed"); return nil }, direct: func() error { t.Fatal("normal original child killed"); return nil }, reap: func() (bool, error) { return true, nil }}
	if err := c.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}
