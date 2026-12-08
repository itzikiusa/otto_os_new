package scripts

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// Deterministic lifecycle fixture: no child, VM, CLI or syscall probe runs.
// Actual opted-in gates separately prove this ordering through NewConfined.
func TestObservedWaitJoinsSamplerBeforeReaping(t *testing.T) {
	samplerEntered := make(chan struct{})
	allowJoin := make(chan struct{})
	finished := make(chan error, 1)
	var mu sync.Mutex
	events := []string{}
	add := func(event string) { mu.Lock(); events = append(events, event); mu.Unlock() }
	expected := errors.New("owned wait status")
	go func() {
		finished <- observedWait(func() { add("stop"); close(samplerEntered); <-allowJoin; add("joined") }, func() error { add("wait"); return expected }, func(err error) {
			if err != expected {
				t.Error("wait error changed")
			}
			add("reaped")
		})
	}()
	<-samplerEntered
	mu.Lock()
	before := append([]string(nil), events...)
	mu.Unlock()
	if len(before) != 1 || before[0] != "stop" {
		t.Fatal("Wait happened before sampler join", before)
	}
	select {
	case <-finished:
		t.Fatal("returned while sampler still running")
	case <-time.After(10 * time.Millisecond):
	}
	close(allowJoin)
	if err := <-finished; err != expected {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 4 || events[0] != "stop" || events[1] != "joined" || events[2] != "wait" || events[3] != "reaped" {
		t.Fatal("lifetime ordering", events)
	}
}
func TestObservedWaitNilObserversPreserveWait(t *testing.T) {
	calls := 0
	expected := errors.New("source wait error")
	actual := observedWait(nil, func() error { calls++; return expected }, nil)
	if calls != 1 || actual != expected {
		t.Fatal("nil observation changed sole Wait", calls, actual)
	}
}
