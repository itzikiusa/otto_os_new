package channels

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceBridgeTurnWithoutFinalReleasesOnIdle(t *testing.T) {
	var polls atomic.Int64
	start := time.Now()
	idle, e := holdChannelTurn(context.Background(), make(chan struct{}), func() bool { return polls.Add(1) >= 2 }, 20*time.Millisecond)
	if e != nil || !idle || time.Since(start) > time.Second {
		t.Fatal(idle, e, time.Since(start))
	}
	done := make(chan struct{})
	result := make(chan bool, 1)
	go func() {
		idle, _ := holdChannelTurn(context.Background(), done, func() bool { return false }, 10*time.Millisecond)
		result <- idle
	}()
	select {
	case <-result:
		t.Fatal("busy turn released")
	case <-time.After(60 * time.Millisecond):
	}
	close(done)
	select {
	case idle := <-result:
		if idle {
			t.Fatal("Final reported idle")
		}
	case <-time.After(time.Second):
		t.Fatal("final not released")
	}
}
func TestSourceBridgeQueuedMessageOneNoticeAndTurnFIFO(t *testing.T) {
	var q receiveFIFO[string]
	first := q.reserve("id")
	second := q.reserve("id")
	third := q.reserve("id")
	defer third.Close()
	var notices atomic.Int64
	result := make(chan error, 1)
	go func() {
		result <- acquireChannelTurn(context.Background(), second, 10*time.Millisecond, func() { notices.Add(1) })
	}()
	time.Sleep(40 * time.Millisecond)
	if notices.Load() != 1 {
		t.Fatal(notices.Load())
	}
	select {
	case <-result:
		t.Fatal("queued entered")
	default:
	}
	first.Close()
	if e := <-result; e != nil {
		t.Fatal(e)
	}
	select {
	case <-third.ready:
		t.Fatal("third leapfrogged")
	default:
	}
	second.Close()
	if e := third.Wait(context.Background()); e != nil {
		t.Fatal(e)
	}
	if notices.Load() != 1 {
		t.Fatal(notices.Load())
	}
}

func TestBridgeImmediatelyOwnedTurnNeverNotifiesEvenAtZeroDelay(t *testing.T) {
	for range 200 {
		var q receiveFIFO[string]
		ticket := q.reserve("id")
		notices := 0
		if e := acquireChannelTurn(context.Background(), ticket, 0, func() { notices++ }); e != nil {
			t.Fatal(e)
		}
		ticket.Close()
		if notices != 0 {
			t.Fatal("source immediate guard emitted a queued notice")
		}
	}
}
