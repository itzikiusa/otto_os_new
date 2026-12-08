package ownedchild

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestInheritedParentEOFCancelsAndJoinsActualServerBody(t *testing.T) {
	parent, child := net.Pipe()
	done := make(chan error, 1)
	entered := make(chan struct{})
	release := make(chan struct{})
	var joined atomic.Bool
	go func() {
		done <- Serve(context.Background(), child, func(ctx context.Context, s Start, ready func(string) error) error {
			if s != validStart() {
				t.Error("wrong selectors")
			}
			if e := ready("127.0.0.1:41001"); e != nil {
				return e
			}
			close(entered)
			<-ctx.Done()
			<-release
			joined.Store(true)
			return ctx.Err()
		})
	}()
	if e := WriteStart(parent, validStart()); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadReady(parent); e != nil {
		t.Fatal(e)
	}
	<-entered
	_ = parent.Close()
	select {
	case <-done:
		t.Fatal("returned before actual daemon body joined")
	default:
	}
	close(release)
	select {
	case e := <-done:
		if !joined.Load() || !errors.Is(e, context.Canceled) {
			t.Fatalf("%v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("parent EOF failed to cancel child")
	}
}
func TestInvalidInheritedStartupNeverCallsComposition(t *testing.T) {
	p, c := net.Pipe()
	done := make(chan error, 1)
	var called atomic.Bool
	go func() {
		done <- Serve(context.Background(), c, func(context.Context, Start, func(string) error) error { called.Store(true); return nil })
	}()
	_, _ = p.Write([]byte{0, 1, 0, 1})
	_ = p.Close()
	select {
	case e := <-done:
		if e == nil || called.Load() {
			t.Fatalf("%v called%v", e, called.Load())
		}
	case <-time.After(time.Second):
		t.Fatal("malformed frame hung")
	}
}
