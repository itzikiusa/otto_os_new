package ownedchild

import (
	"context"
	"errors"
	"io"
	"sync"
)

// Serve owns the inherited parent lifetime. It returns only after the actual
// server body joins. EOF, unexpected input, or parent cancellation retires it.
func Serve(parent context.Context, control io.ReadWriteCloser, run func(context.Context, Start, func(string) error) error) error {
	if parent == nil || control == nil || run == nil {
		return errors.New("owned child requires inherited control and actual server")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer control.Close()
	var closeOnce sync.Once
	closeControl := func() { closeOnce.Do(func() { _ = control.Close() }) }
	watchDone := make(chan struct{})
	go func() { defer close(watchDone); <-ctx.Done(); closeControl() }()
	request, e := ReadStart(control)
	if e != nil {
		cancel()
		<-watchDone
		return e
	}
	eofDone := make(chan struct{})
	go func() { defer close(eofDone); var unexpected [1]byte; _, _ = control.Read(unexpected[:]); cancel() }()
	var readyMu sync.Mutex
	readySent := false
	ready := func(address string) error {
		readyMu.Lock()
		defer readyMu.Unlock()
		if readySent {
			return errors.New("owned readiness already sent")
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := WriteReady(control, Ready{Version: 1, Address: address}); e != nil {
			return e
		}
		readySent = true
		return nil
	}
	runContext := ctx
	if request.Adoption != nil {
		inherited, ok := control.(*inheritedControl)
		if !ok {
			e = errors.New("first activation requires original inherited FD3/4 control")
		} else {
			runContext, e = bindStartupAuthority(ctx, inherited, request)
		}
	}
	if e == nil {
		e = run(runContext, request, ready)
	}
	cancel()
	closeControl()
	<-watchDone
	<-eofDone
	return e
}
