package websocket

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestTerminalSnapshotWorkProcessWideFourAndCanceledWait(t *testing.T) {
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(4)
	for i := 0; i < 4; i++ {
		go func() {
			defer workers.Done()
			_, e := terminalWork(context.Background(), func() int { entered <- struct{}{}; <-release; return 1 })
			if e != nil {
				t.Error(e)
			}
		}()
	}
	for i := 0; i < 4; i++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("four build permits unavailable")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	if _, e := terminalWork(ctx, func() int { ran = true; return 0 }); !errors.Is(e, context.Canceled) || ran {
		t.Fatal("canceled waiter ran", e)
	}
	waiting := make(chan struct{})
	done := make(chan struct{})
	go func() { defer close(done); terminalWork(context.Background(), func() int { close(waiting); return 1 }) }()
	select {
	case <-waiting:
		t.Fatal("fifth concurrent build started")
	case <-time.After(10 * time.Millisecond):
	}
	close(release)
	workers.Wait()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancellation leaked permit")
	}
}
func TestTerminalWorkPanicReturnsFailureAndReleasesPermit(t *testing.T) {
	func() {
		defer func() {
			if recover() != nil {
				t.Error("source off_worker panic escaped")
			}
		}()
		if _, e := terminalWork(context.Background(), func() int { panic("fixture formatter") }); e == nil {
			t.Error("panic was reported as successful work")
		}
	}()
	if got, e := terminalWork(context.Background(), func() int { return 7 }); e != nil || got != 7 {
		t.Fatal(got, e)
	}
}
