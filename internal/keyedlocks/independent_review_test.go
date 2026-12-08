package keyedlocks

import (
	"context"
	"errors"
	"testing"
)

func TestReviewCancelledMiddleWaiterKeepsLiveIdentityAndFIFO(t *testing.T) {
	l := New[string]()
	h := l.Handle("same")
	first, err := h.Lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	next := make(chan *Guard[string], 1)
	go func() { g, _ := l.Lock(context.Background(), "same"); next <- g }()
	waitQueued(t, l, "same", 1)
	ctx, cancel := context.WithCancel(context.Background())
	middle := make(chan error, 1)
	go func() {
		g, err := h.Lock(ctx)
		if g != nil {
			g.Close()
		}
		middle <- err
	}()
	waitQueued(t, l, "same", 2)
	last := make(chan *Guard[string], 1)
	go func() { g, _ := l.Lock(context.Background(), "same"); last <- g }()
	waitQueued(t, l, "same", 3)
	h.Close()
	cancel()
	if err := <-middle; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if l.Len() != 1 {
		t.Fatal("closed handle or canceled waiter retired a live mutex")
	}
	first.Close()
	g := <-next
	if g == nil {
		t.Fatal("first queued owner lost")
	}
	if bypass, ok := l.TryLock("same"); ok {
		bypass.Close()
		t.Fatal("new handle bypassed surviving queued owners")
	}
	select {
	case late := <-last:
		late.Close()
		t.Fatal("middle cancellation broke FIFO")
	default:
	}
	g.Close()
	(<-last).Close()
	if !l.IsEmpty() {
		t.Fatal("final owner retained entry")
	}
}
