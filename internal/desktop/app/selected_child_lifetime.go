package app

import (
	"context"
	"errors"
	"otto/internal/desktop/ownedchild"
	"sync"
)

// selectedChildOwner is the retained original Run/Wait owner of the daemon
// started after DATA_READY. Listener Ready alone does not release Start: the
// production admission function must join actual native registration first.
type selectedChildOwner struct {
	mu               sync.Mutex
	ctx              context.Context
	cancel           context.CancelFunc
	request          ownedchild.Start
	start            func(context.Context) (ownedchild.Child, error)
	admit            func(context.Context, ownedchild.Ready) error
	started, closing bool
	admitted, done   chan struct{}
	result           error
}

func newSelectedChildOwner(parent context.Context, request ownedchild.Start, start func(context.Context) (ownedchild.Child, error), admit func(context.Context, ownedchild.Ready) error) *selectedChildOwner {
	if parent == nil {
		parent = context.Background()
		start = nil
	}
	ctx, cancel := context.WithCancel(parent)
	return &selectedChildOwner{ctx: ctx, cancel: cancel, request: request, start: start, admit: admit, admitted: make(chan struct{}), done: make(chan struct{})}
}
func (o *selectedChildOwner) Start(ctx context.Context) error {
	if o == nil || ctx == nil {
		return errors.New("selected child requires its owning context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	o.mu.Lock()
	if o.started || o.closing || o.ctx.Err() != nil || o.start == nil || o.admit == nil {
		o.mu.Unlock()
		return errors.New("selected child was already started, closed, or unavailable")
	}
	o.started = true
	o.mu.Unlock()
	go o.run()
	select {
	case <-ctx.Done():
		o.cancel()
		<-o.done
		o.mu.Lock()
		result := o.result
		o.mu.Unlock()
		return errors.Join(ctx.Err(), result)
	case <-o.done:
		o.mu.Lock()
		err := o.result
		o.mu.Unlock()
		if err == nil {
			return errors.New("selected child exited before activation settled")
		}
		return err
	case <-o.admitted:
		select {
		case <-o.ctx.Done():
			return o.ctx.Err()
		case <-o.done:
			o.mu.Lock()
			err := o.result
			o.mu.Unlock()
			if err == nil {
				return errors.New("selected child retired during admission")
			}
			return err
		default:
			return nil
		}
	}
}
func (o *selectedChildOwner) run() {
	err := ownedchild.Run(o.ctx, o.request, o.start, func(ctx context.Context, ready ownedchild.Ready) error {
		if err := o.admit(ctx, ready); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		close(o.admitted)
		<-ctx.Done()
		return nil
	})
	o.mu.Lock()
	o.result = err
	close(o.done)
	o.mu.Unlock()
}

// Keep non-cancellation errors even when shutdown also cancels the original
// control. Close reports borrower drain, so cancellation-only completion is
// expected even if the outer selected runtime canceled its parent first.
// Authentication/Wait/unexpected-exit failures cannot be erased by Close.
func onlySelectedCancellation(err error) bool {
	if err == nil {
		return false
	}
	if err == context.Canceled {
		return true
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		children := joined.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !onlySelectedCancellation(child) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return onlySelectedCancellation(wrapped.Unwrap())
	}
	return false
}
func (o *selectedChildOwner) Close(ctx context.Context) error {
	if o == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("selected child drain requires context")
	}
	o.mu.Lock()
	if !o.closing {
		o.closing = true
		if !o.started {
			close(o.done)
		}
	}
	o.mu.Unlock()
	o.cancel()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-o.done:
		o.mu.Lock()
		err := o.result
		o.mu.Unlock()
		if onlySelectedCancellation(err) {
			return nil
		}
		return err
	}
}
func (o *selectedChildOwner) ShutdownComplete() bool {
	if o == nil {
		return true
	}
	select {
	case <-o.done:
		return true
	default:
		return false
	}
}
