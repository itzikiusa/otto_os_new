package websocket

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestTerminalInputQueueByteBudgetOrderAndDeferredControls(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var writes [][]byte
	q := newTerminalInputQueue(ctx, func(ctx context.Context, b []byte, user bool) error {
		mu.Lock()
		writes = append(writes, append([]byte(nil), b...))
		n := len(writes)
		mu.Unlock()
		if n == 1 {
			close(first)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}, func(*uint64) {})
	defer q.Close()
	q.Push(bytes.Repeat([]byte{'a'}, terminalInputBudget), true, nil)
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("writer not running")
	}
	q.Push([]byte("b"), true, nil)
	if !q.Reading() {
		t.Fatal("one deferred byte stopped control reads")
	}
	q.Push(bytes.Repeat([]byte{'c'}, terminalInputDefer), false, nil)
	if q.Reading() {
		t.Fatal("deferred bytes exceeded bound without backpressure")
	}
	close(release)
	deadline := time.After(2 * time.Second)
	for !q.Reading() {
		select {
		case <-q.Capacity():
			q.Flush()
		case <-deadline:
			t.Fatal("budget never released")
		}
	}
	for i := 0; i < 3; i++ {
		select {
		case e := <-q.Results():
			if e != nil {
				t.Fatal(e)
			}
		case <-q.Capacity():
			q.Flush()
			i--
		case <-deadline:
			t.Fatal("writes missing")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(writes) != 3 || string(writes[1]) != "b" || len(writes[2]) != terminalInputDefer {
		t.Fatal("input order or user boundary changed")
	}
}
func TestTerminalInputQueueRevokesQueuedAndRollsBackFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	var previous *uint64
	rollback := make(chan struct{}, 1)
	q := newTerminalInputQueue(ctx, func(ctx context.Context, b []byte, user bool) error {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return errors.New("fixture write failed")
	}, func(p *uint64) { previous = p; rollback <- struct{}{} })
	defer q.Close()
	q.Push([]byte("first"), true, terminalPrevious(7))
	<-started
	q.Push([]byte("queued"), true, nil)
	q.Revoke()
	close(release)
	select {
	case <-rollback:
	case <-time.After(time.Second):
		t.Fatal("missing rollback")
	}
	if previous == nil || *previous != 7 {
		t.Fatal(previous)
	}
	select {
	case <-q.Capacity():
	case <-time.After(time.Second):
		t.Fatal("budget leak")
	}
	time.Sleep(10 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("revoked queued writes=%d", calls)
	}
}

func terminalPrevious(v uint64) *uint64 { return &v }
