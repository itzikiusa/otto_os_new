package ownedcommand

import (
	"context"
	"errors"
	"syscall"
)

// ExitNotification retains one non-reaping exit observer for an original child.
// Waiter cancellation never cancels or replaces this native observer.
type ExitNotification struct {
	done chan struct{}
	err  error
}

func NewExitNotification(waitExit func() error) *ExitNotification {
	n := &ExitNotification{done: make(chan struct{})}
	if waitExit == nil {
		n.err = errors.New("original-child exit observer is required")
		close(n.done)
		return n
	}
	go func() { defer close(n.done); n.err = waitExit() }()
	return n
}
func (n *ExitNotification) Done() <-chan struct{} { return n.done }

// WaitWithNotification is the original-child protocol with a retained exit event.
// A nil notification preserves the existing platform fallback.
func WaitWithNotification(ctx context.Context, n *ExitNotification, observe func() (bool, error), stop, wait func() error) error {
	if n == nil {
		return Wait(ctx, observe, stop, wait)
	}
	if ctx == nil || observe == nil || stop == nil || wait == nil {
		return OwnershipError{errors.New("notified wait requires original-child callbacks and context")}
	}
	select {
	case <-n.done:
	case <-ctx.Done():
	}
	// The event is never signal authority. Lost notification ownership or a
	// fresh nonblocking probe must fail before even entering retirement.
	select {
	case <-n.done:
		if errors.Is(n.err, syscall.ECHILD) {
			return OwnershipError{errors.Join(ctx.Err(), n.err)}
		}
	default:
	}
	if _, e := observe(); e != nil {
		return OwnershipError{errors.Join(ctx.Err(), e)}
	}
	if e := stop(); e != nil {
		return OwnershipError{errors.Join(ctx.Err(), e)}
	}
	// Successful group proof is not a join of the original blocking observer.
	// Outer waiter deadlines may return, but cannot discard this retained owner.
	<-n.done
	if errors.Is(n.err, syscall.ECHILD) {
		return OwnershipError{errors.Join(ctx.Err(), n.err)}
	}
	exited, observedErr := observe()
	if observedErr != nil || !exited {
		return OwnershipError{errors.Join(ctx.Err(), n.err, observedErr, errors.New("original child exit remains unproved after retirement"))}
	}
	return errors.Join(ctx.Err(), n.err, wait())
}
