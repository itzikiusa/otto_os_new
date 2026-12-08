package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestServerShutdownRetainsActualOwnerSequenceAndRetries(t *testing.T) {
	var app, store, profile atomic.Int32
	var safe atomic.Bool
	owner := &serverShutdown{closeApplication: func() bool { app.Add(1); return safe.Load() }, closeStore: func() error { store.Add(1); return nil }, closeProfile: func() error { profile.Add(1); return nil }}
	server := &Server{shutdown: owner, shutdownReady: true}
	if err := server.RetryShutdown(context.Background()); !errors.Is(err, ErrShutdownRetained) {
		t.Fatal(err)
	}
	if app.Load() != 1 || store.Load() != 0 || profile.Load() != 0 {
		t.Fatal("native failure released outer owners", app.Load(), store.Load(), profile.Load())
	}
	safe.Store(true)
	if err := server.RetryShutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if app.Load() != 2 || store.Load() != 1 || profile.Load() != 1 {
		t.Fatal(app.Load(), store.Load(), profile.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := server.RetryShutdown(ctx); err != nil {
		t.Fatal("already proved outer shutdown lost idempotence", err)
	}
}
func TestServerShutdownWaitDeadlineRetainsOriginalAttempt(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var app, store, profile atomic.Int32
	owner := &serverShutdown{closeApplication: func() bool { app.Add(1); close(entered); <-release; return true }, closeStore: func() error { store.Add(1); return nil }, closeProfile: func() error { profile.Add(1); return nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Millisecond)
	defer cancel()
	if err := owner.Close(ctx); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrShutdownRetained) {
		close(release)
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("owned cleanup not started")
	}
	if store.Load() != 0 || profile.Load() != 0 {
		close(release)
		t.Fatal("deadline released outer borrowers")
	}
	close(release)
	if err := owner.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if app.Load() != 1 || store.Load() != 1 || profile.Load() != 1 {
		t.Fatal("deadline replaced the original cleanup attempt", app.Load(), store.Load(), profile.Load())
	}
}
func TestServerShutdownReportsTerminalIOErrorsOnlyAfterBorrowersJoin(t *testing.T) {
	var app, store, profile atomic.Int32
	owner := &serverShutdown{closeApplication: func() bool { app.Add(1); return true }, closeStore: func() error { store.Add(1); return syscall.EIO }, closeProfile: func() error { profile.Add(1); return syscall.EBADF }}
	for i := 0; i < 2; i++ {
		err := owner.Close(context.Background())
		if !errors.Is(err, syscall.EIO) || !errors.Is(err, syscall.EBADF) || errors.Is(err, ErrShutdownRetained) {
			t.Fatal("outer close errors changed source semantics", err)
		}
	}
	if app.Load() != 1 || store.Load() != 1 || profile.Load() != 1 {
		t.Fatal(app.Load(), store.Load(), profile.Load())
	}
}
func TestServerRunOwnerWaitsForProofWithBackoffAndBoundedLogs(t *testing.T) {
	var app, store, profile, pause atomic.Int32
	var output synchronizedShutdownLog
	owner := &serverShutdown{closeApplication: func() bool { return app.Add(1) >= 4 }, closeStore: func() error { store.Add(1); return nil }, closeProfile: func() error { profile.Add(1); return nil }}
	waitServerShutdown(owner, slog.New(slog.NewTextHandler(&output, nil)), func() { pause.Add(1) })
	if app.Load() != 4 || pause.Load() != 3 || store.Load() != 1 || profile.Load() != 1 {
		t.Fatal(app.Load(), pause.Load(), store.Load(), profile.Load())
	}
	if strings.Count(output.String(), "daemon shutdown incomplete") != 1 {
		t.Fatal("shutdown retry diagnostics were unbounded", output.String())
	}
}

type synchronizedShutdownLog struct {
	mu    sync.Mutex
	value strings.Builder
}

func (w *synchronizedShutdownLog) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.value.Write(b)
}
func (w *synchronizedShutdownLog) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.value.String()
}

var _ io.Writer = (*synchronizedShutdownLog)(nil)

func TestServerRetryCannotStartBeforeOuterBorrowersRetire(t *testing.T) {
	var calls atomic.Int32
	owner := &serverShutdown{closeApplication: func() bool { calls.Add(1); return true }, closeStore: func() error { return nil }, closeProfile: func() error { return nil }}
	server := &Server{shutdown: owner}
	if err := server.RetryShutdown(context.Background()); !errors.Is(err, ErrShutdownRetained) || calls.Load() != 0 {
		t.Fatal("retry API started destructive shutdown while outer borrowers were active", err, calls.Load())
	}
	server.mu.Lock()
	server.shutdownReady = true
	server.mu.Unlock()
	if err := server.RetryShutdown(context.Background()); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}
