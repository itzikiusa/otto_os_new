package keyedlocks

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestSourceSameKeySerialisesAndOtherKeysDoNot(t *testing.T) {
	l := New[string]()
	g, e := l.Lock(context.Background(), "a")
	if e != nil {
		t.Fatal(e)
	}
	if a, ok := l.TryLock("a"); ok || a != nil {
		t.Fatal("held key locked twice")
	}
	b, ok := l.TryLock("b")
	if !ok {
		t.Fatal("other key blocked")
	}
	b.Close()
	g.Close()
	a, ok := l.TryLock("a")
	if !ok {
		t.Fatal("released key unavailable")
	}
	a.Close()
}
func TestSourceReleasedKeysPruned(t *testing.T) {
	l := New[string]()
	for i := 0; i < 100; i++ {
		g, e := l.Lock(context.Background(), fmt.Sprint(i))
		if e != nil {
			t.Fatal(e)
		}
		g.Close()
	}
	held, _ := l.Lock(context.Background(), "held")
	if l.Len() != 1 {
		t.Fatal("wrong live count")
	}
	l.mu.Lock()
	n := len(l.entries)
	l.mu.Unlock()
	if n != 1 {
		t.Fatal("dead entries retained")
	}
	held.Close()
	if !l.IsEmpty() {
		t.Fatal("registry not empty")
	}
}
func TestSourceWaiterSharesHoldersMutex(t *testing.T) {
	l := New[string]()
	g, _ := l.Lock(context.Background(), "k")
	done := make(chan *Guard[string], 1)
	go func() { a, _ := l.Lock(context.Background(), "k"); done <- a }()
	waitQueued(t, l, "k", 1)
	select {
	case <-done:
		t.Fatal("waiter completed while held")
	default:
	}
	g.Close()
	g2 := <-done
	defer g2.Close()
	if a, ok := l.TryLock("k"); ok || a != nil {
		t.Fatal("waiter got different mutex")
	}
}
func TestSourcePanicDoesNotPoisonMap(t *testing.T) {
	l := New[string]()
	panicked := false
	func() {
		defer func() { panicked = recover() != nil }()
		l.mu.Lock()
		defer l.mu.Unlock()
		panic("private poison")
	}()
	if !panicked {
		t.Fatal("panic not observed")
	}
	g, ok := l.TryLock("k")
	if !ok {
		t.Fatal("lock poisoned")
	}
	g.Close()
}
func TestQueuedOwnerBarsTryLockAndContextCancelReleases(t *testing.T) {
	var l Locks[string]
	g, _ := l.Lock(context.Background(), "k")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		a, e := l.Lock(ctx, "k")
		if a != nil {
			a.Close()
		}
		done <- e
	}()
	waitQueued(t, &l, "k", 1)
	if a, ok := l.TryLock("k"); ok || a != nil {
		t.Fatal("queued key bypassed")
	}
	cancel()
	if !errors.Is(<-done, context.Canceled) {
		t.Fatal("cancellation not returned")
	}
	g.Close()
	g.Close()
	if !l.IsEmpty() {
		t.Fatal("canceled waiter retained entry")
	}
}
func TestHandleKeepsIdentityUntilExplicitRelease(t *testing.T) {
	l := New[string]()
	h := l.Handle("k")
	g, _ := h.Lock(context.Background())
	h.Close()
	if l.Len() != 1 {
		t.Fatal("guard lost retained identity")
	}
	g.Close()
	if !l.IsEmpty() {
		t.Fatal("handle retained after Close")
	}
	if g, e := h.Lock(context.Background()); g != nil || !errors.Is(e, ErrClosedHandle) {
		t.Fatal("closed handle accepted lock")
	}
	if g, ok := h.TryLock(); ok || g != nil {
		t.Fatal("closed handle TryLock accepted")
	}
}
func TestFIFOQueuedOwners(t *testing.T) {
	l := New[string]()
	first, _ := l.Lock(context.Background(), "k")
	next := make(chan *Guard[string], 1)
	last := make(chan *Guard[string], 1)
	go func() { g, _ := l.Lock(context.Background(), "k"); next <- g }()
	waitQueued(t, l, "k", 1)
	go func() { g, _ := l.Lock(context.Background(), "k"); last <- g }()
	waitQueued(t, l, "k", 2)
	first.Close()
	g := <-next
	select {
	case <-last:
		t.Fatal("FIFO bypassed")
	default:
	}
	g.Close()
	(<-last).Close()
}
func waitQueued(t *testing.T, l *Locks[string], k string, n int) {
	t.Helper()
	until := time.Now().Add(time.Second)
	for time.Now().Before(until) {
		l.mu.Lock()
		e := l.entries[k]
		l.mu.Unlock()
		if e != nil {
			e.mu.Lock()
			got := len(e.waiters)
			e.mu.Unlock()
			if got >= n {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("waiter not queued")
}
