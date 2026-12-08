package ownedtool

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestSameStackJoinRetainsOriginalUntilPositiveCleanupAndFirstError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		first := errors.New("original retirement diagnostic")
		entered, release := make(chan struct{}), make(chan struct{})
		var closeRelease sync.Once
		defer closeRelease.Do(func() { close(release) })
		var safe, exited atomic.Bool
		var waits, diagnostics atomic.Int32
		c := &Child{observe: func() (bool, error) { return exited.Load(), nil }, quiet: func() (bool, error) { return exited.Load(), nil }, group: func() error {
			if !safe.Load() {
				return first
			}
			return nil
		}, direct: func() error {
			if safe.Load() {
				exited.Store(true)
			}
			return nil
		}, reap: func() (bool, error) { waits.Add(1); return true, nil }, diagnose: func(error) { diagnostics.Add(1) }, pause: func(time.Duration) { close(entered); <-release }}
		done := make(chan error, 1)
		go func() { done <- c.Join(ctx) }()
		<-entered
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("caller released unproved original child")
		default:
		}
		if waits.Load() != 0 || diagnostics.Load() != 1 {
			t.Fatal(waits.Load(), diagnostics.Load())
		}
		safe.Store(true)
		closeRelease.Do(func() { close(release) })
		synctest.Wait()
		if err := <-done; !errors.Is(err, first) || !errors.Is(err, context.Canceled) || waits.Load() != 1 || diagnostics.Load() != 1 {
			t.Fatal(err, waits.Load(), diagnostics.Load())
		}
		if _, ok := retained.Load(c); ok {
			t.Fatal("positive cleanup retained failed lease")
		}
	})
}

func TestSameStackRetryBackoffIsCappedAndDiagnosticIsOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var attempts, diagnostics, waits int
	var exited bool
	var delays []time.Duration
	failure := errors.New("transient retirement failure")
	c := &Child{observe: func() (bool, error) { return exited, nil }, quiet: func() (bool, error) { return exited, nil }, group: func() error {
		attempts++
		if attempts <= 12 {
			return failure
		}
		return nil
	}, direct: func() error {
		if attempts > 12 {
			exited = true
		}
		return nil
	}, reap: func() (bool, error) { waits++; return true, nil }, diagnose: func(error) { diagnostics++ }, pause: func(d time.Duration) { delays = append(delays, d) }}
	if err := c.Join(ctx); !errors.Is(err, failure) || waits != 1 || diagnostics != 1 || len(delays) != 12 {
		t.Fatal(err, waits, diagnostics, delays)
	}
	for i, delay := range delays {
		if delay < 10*time.Millisecond || delay > time.Second || i > 0 && delay < delays[i-1] {
			t.Fatal("unbounded or busy retry", delays)
		}
	}
}

func TestLostOriginalWaitOwnershipIsLatchedAcrossRetry(t *testing.T) {
	c := &Child{observe: func() (bool, error) { return false, syscall.ECHILD }, quiet: func() (bool, error) { t.Fatal("lost group queried"); return false, nil }, group: func() error { t.Fatal("lost group signaled"); return nil }, direct: func() error { t.Fatal("lost child signaled"); return nil }, reap: func() (bool, error) { t.Fatal("lost child reaped"); return false, nil }}
	defer retained.Delete(c)
	if err := c.Wait(context.Background()); !errors.Is(err, syscall.ECHILD) {
		t.Fatal(err)
	}
	c.observe = func() (bool, error) {
		t.Fatal("a replacement child was probed after original ECHILD")
		return true, nil
	}
	if err := c.Wait(context.Background()); !errors.Is(err, syscall.ECHILD) {
		t.Fatal(err)
	}
}
