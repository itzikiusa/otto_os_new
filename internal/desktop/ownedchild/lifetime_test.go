package ownedchild

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeChild struct {
	control     net.Conn
	exit        chan struct{}
	waitRelease chan struct{}
	waited      atomic.Bool
	err         error
	once        sync.Once
}

func (f *fakeChild) Control() io.ReadWriteCloser { return f.control }
func (f *fakeChild) Wait() error {
	<-f.exit
	if f.waitRelease != nil {
		<-f.waitRelease
	}
	f.waited.Store(true)
	return f.err
}
func childFixture(t *testing.T, ready bool) (*fakeChild, func(context.Context) (Child, error)) {
	t.Helper()
	p, c := net.Pipe()
	f := &fakeChild{control: p, exit: make(chan struct{})}
	go func() {
		defer c.Close()
		defer f.once.Do(func() { close(f.exit) })
		if _, e := ReadStart(c); e != nil {
			return
		}
		if !ready {
			return
		}
		if e := WriteReady(c, Ready{Version: 1, Address: "127.0.0.1:42001"}); e != nil {
			return
		}
		var one [1]byte
		_, _ = c.Read(one[:])
	}()
	return f, func(context.Context) (Child, error) { return f, nil }
}
func TestOwnedChildCanceledBeforeStartNeverAcquiresChild(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	err := Run(ctx, validStart(), func(context.Context) (Child, error) { calls++; return nil, errors.New("must not run") }, func(context.Context, Ready) error { return errors.New("must not expose UI") })
	if !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatalf("%v calls%d", err, calls)
	}
}
func TestOwnedChildReadyThenShellExitClosesFDAndJoins(t *testing.T) {
	f, start := childFixture(t, true)
	sentinel := errors.New("shell result")
	called := false
	err := Run(context.Background(), validStart(), start, func(ctx context.Context, r Ready) error {
		called = true
		if ctx.Err() != nil || r.Address != "127.0.0.1:42001" || f.waited.Load() {
			t.Fatal("wrong ready lifetime")
		}
		return sentinel
	})
	if !called || !f.waited.Load() || !errors.Is(err, sentinel) {
		t.Fatalf("called%v joined%v err%v", called, f.waited.Load(), err)
	}
}
func TestOwnedChildPrematureExitNeverExposesShell(t *testing.T) {
	f, start := childFixture(t, false)
	called := false
	err := Run(context.Background(), validStart(), start, func(context.Context, Ready) error { called = true; return nil })
	if err == nil || called || !f.waited.Load() {
		t.Fatalf("called%v joined%v err%v", called, f.waited.Load(), err)
	}
}
func TestOwnedChildCancelRetainsOwnerUntilActualWaitReturns(t *testing.T) {
	f, start := childFixture(t, true)
	f.waitRelease = make(chan struct{})
	ready := make(chan struct{})
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		done <- Run(ctx, validStart(), start, func(c context.Context, _ Ready) error { close(ready); <-c.Done(); return c.Err() })
	}()
	<-ready
	cancel()
	<-f.exit
	select {
	case <-done:
		t.Fatal("returned before sole Wait joined")
	default:
	}
	close(f.waitRelease)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !f.waited.Load() {
			t.Fatalf("%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("owned wait never joined")
	}
}
func TestOwnedChildPartialStartErrorStillJoinsReturnedOwner(t *testing.T) {
	p, c := net.Pipe()
	defer c.Close()
	f := &fakeChild{control: p, exit: make(chan struct{})}
	close(f.exit)
	sentinel := errors.New("start diagnostic")
	err := Run(context.Background(), validStart(), func(context.Context) (Child, error) { return f, sentinel }, func(context.Context, Ready) error { t.Fatal("exposed UI after start failure"); return nil })
	if !errors.Is(err, sentinel) || !f.waited.Load() {
		t.Fatalf("%v joined%v", err, f.waited.Load())
	}
}
