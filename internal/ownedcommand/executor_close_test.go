package ownedcommand

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func blockedCaptureFixture(t *testing.T) (*Executor, chan struct{}, <-chan struct{}, *atomic.Int32, []string) {
	t.Helper()
	dir := t.TempDir()
	e, err := NewExecutor(context.Background(), ExecutorOptions{Environment: []string{}, TempDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := os.CreateTemp(dir, "stdout-")
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := os.CreateTemp(dir, "stderr-")
	if err != nil {
		t.Fatal(err)
	}
	release, entered := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var exited atomic.Bool
	waits := new(atomic.Int32)
	lease := &capture{stdout: stdout, stderr: stderr, observeFn: func() (bool, error) { return exited.Load(), nil }, stopFn: func() error { once.Do(func() { close(entered) }); <-release; exited.Store(true); return nil }, waitFn: func() (bool, error) { waits.Add(1); return true, nil }}
	e.mu.Lock()
	e.leases[lease] = struct{}{}
	lease.failed = true
	e.unproved = true
	e.mu.Unlock()
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		e.Close(context.Background())
	})
	return e, release, entered, waits, []string{stdout.Name(), stderr.Name()}
}
func TestExecutorCloseDeadlineRetainsOriginalCleanupWorkerAndCaptures(t *testing.T) {
	e, release, entered, waits, paths := blockedCaptureFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.Close(ctx) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("owned retirement did not begin")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(50 * time.Millisecond):
		close(release)
		<-done
		t.Fatal("Close deadline blocked inside retained native retirement")
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Fatal("waiter deadline deleted native-owned capture", p, err)
		}
	}
	e.mu.Lock()
	retained := len(e.leases) == 1
	e.mu.Unlock()
	if !retained || waits.Load() != 0 {
		t.Fatal("deadline forgot/reaped original lease", retained, waits.Load())
	}
	close(release)
	if err := e.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if waits.Load() != 1 {
		t.Fatal("original child reaped more than once", waits.Load())
	}
	for _, p := range paths {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("proved capture not cleaned", p, err)
		}
	}
}
func TestExecutorConcurrentCloseWaiterDoesNotReplaceCleanupOwner(t *testing.T) {
	e, release, entered, waits, _ := blockedCaptureFixture(t)
	first := make(chan error, 1)
	go func() { first <- e.Close(context.Background()) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("first close did not retire")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	second := make(chan error, 1)
	go func() { second <- e.Close(ctx) }()
	select {
	case err := <-second:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(50 * time.Millisecond):
		close(release)
		<-first
		<-second
		t.Fatal("concurrent Close waiter blocked behind original cleanup")
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if waits.Load() != 1 {
		t.Fatal(waits.Load())
	}
	if err := e.Close(ctx); err != nil {
		t.Fatal("completed cleanup lost idempotence", err)
	}
}
