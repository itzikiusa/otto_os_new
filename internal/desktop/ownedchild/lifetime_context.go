package ownedchild

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
)

// Lifetime is the acquired daemon's original close/join authority. A native
// quit must complete this join before committing a process-terminating Quit.
// A context deadline does not acknowledge shutdown; callers may retry Close.
type Lifetime interface {
	Close(context.Context) error
	ShutdownComplete() bool
}

type lifetimeContextKey struct{}

// runLifetime shares the original Wait completion with both the native quit
// gate and Run's return path. Neither Close nor a retry calls Child.Wait.
type runLifetime struct {
	control   io.ReadWriteCloser
	closing   atomic.Bool
	closeOnce sync.Once
	done      chan struct{}
	err       error // Written once, before closing done.
}

func (l *runLifetime) stop() {
	l.closeOnce.Do(func() { _ = l.control.Close() })
}

func (l *runLifetime) Close(ctx context.Context) error {
	if ctx == nil {
		return errors.New("owned daemon shutdown requires a context")
	}
	// Mark the expected shutdown before closing the original control channel.
	// Even a canceled join requests shutdown, retaining this same owner for retry.
	l.closing.Store(true)
	l.stop()
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-l.done:
		return l.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *runLifetime) ShutdownComplete() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// FromContext returns authority only from an actual Run-owned shell context.
// Shared/installed daemon contexts carry no ownership and must not be stopped.
func FromContext(ctx context.Context) Lifetime {
	if ctx == nil {
		return nil
	}
	owner, _ := ctx.Value(lifetimeContextKey{}).(Lifetime)
	return owner
}
