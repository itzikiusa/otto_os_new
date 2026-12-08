package ownedchild

import (
	"context"
	"errors"
	"io"
)

// Child is the original acquired process owner. Wait is called exactly once.
// Closing Control cancels the actual child daemon; no PID/group signals occur.
type Child interface {
	Control() io.ReadWriteCloser
	Wait() error
}

func Run(ctx context.Context, request Start, start func(context.Context) (Child, error), shell func(context.Context, Ready) error) error {
	if ctx == nil || start == nil || shell == nil {
		return errors.New("owned daemon requires actual startup and shell")
	}
	if e := request.Validate(); e != nil {
		return e
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	child, e := start(ctx)
	if child == nil {
		if e == nil {
			e = errors.New("starter returned no owned child")
		}
		return e
	}
	control := child.Control()
	if control == nil {
		return errors.Join(e, errors.New("owned child has no control channel"), child.Wait())
	}
	if e != nil {
		_ = control.Close()
		return errors.Join(e, child.Wait())
	}
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	lifetime := &runLifetime{control: control, done: make(chan struct{})}
	go func() {
		err := child.Wait()
		unexpected := !lifetime.closing.Load() && ctx.Err() == nil
		if unexpected && err == nil {
			err = errors.New("owned daemon exited before shell shutdown")
		}
		lifetime.err = err
		lifetime.stop()
		close(lifetime.done)
		cancel()
	}()
	watcherDone := make(chan struct{})
	go func() { defer close(watcherDone); <-childCtx.Done(); lifetime.stop() }()
	var result error
	if e = WriteStart(control, request); e != nil {
		result = e
	} else {
		ready, readErr := ReadReady(control)
		if readErr != nil {
			result = readErr
		} else if e = childCtx.Err(); e != nil {
			result = e
		} else {
			result = shell(context.WithValue(childCtx, lifetimeContextKey{}, Lifetime(lifetime)), ready)
		}
	}
	joinErr := lifetime.Close(context.Background())
	cancel()
	<-watcherDone
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), result, joinErr)
	}
	return errors.Join(result, joinErr)
}
