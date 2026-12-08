package telemetrycollector

import (
	"context"
	"otto/internal/processidentity"
	"sync"
	"testing"
	"time"
)

// This models only the scoped owner's documented boundary: a borrowed live
// peer, a lease canceled by that peer/caller, and stop notification independent
// of peer EOF. It creates no process identity authority and reads no process.
type independentStopOnlyDesktopOwner struct {
	ctx     context.Context
	cancel  context.CancelFunc
	stopped chan struct{}
	once    sync.Once
}

func (o *independentStopOnlyDesktopOwner) Identity(context.Context, *processidentity.Inspector) (processidentity.Basic, error) {
	return processidentity.Basic{}, nil
}
func (o *independentStopOnlyDesktopOwner) Done() <-chan struct{} { return o.ctx.Done() }
func (o *independentStopOnlyDesktopOwner) sampleLease(c context.Context, _ *processidentity.Inspector) (context.Context, func(), error) {
	ctx, cancel := context.WithCancel(o.ctx)
	stop := context.AfterFunc(c, cancel)
	return ctx, func() { stop(); cancel() }, nil
}
func (o *independentStopOnlyDesktopOwner) stop()                      { o.once.Do(func() { close(o.stopped) }) }
func (o *independentStopOnlyDesktopOwner) join(context.Context) error { return nil }
func (o *independentStopOnlyDesktopOwner) shutdownComplete() bool     { return true }

func TestIndependentExplicitDesktopRegistrationCloseCancelsScopedRead(t *testing.T) {
	peerCtx, peerCancel := context.WithCancel(context.Background())
	defer peerCancel()
	owner := &independentStopOnlyDesktopOwner{ctx: peerCtx, cancel: peerCancel, stopped: make(chan struct{})}
	r := newDesktopRegistration(nil, nil, owner, processidentity.Basic{}, nil, nil)
	sampleCtx, release, err := r.beginSample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	readDone := make(chan struct{})
	go func() { defer close(readDone); defer release(); <-sampleCtx.Done() }()
	closed := make(chan error, 1)
	go func() { closed <- r.Close(context.Background()) }()
	select {
	case err = <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(250 * time.Millisecond):
		peerCancel()
		<-readDone
		err = <-closed
		t.Fatal("explicit registration.Close did not cancel and join a scoped native read while borrowed peer remained live")
	}
	select {
	case <-readDone:
	default:
		t.Fatal("registration Close returned before admitted read joined")
	}
	if peerCtx.Err() != nil {
		t.Fatal("closing registration revoked borrowed peer")
	}
	if !r.ShutdownComplete() {
		t.Fatal("closed registration still owns sampling")
	}
}
