package channels

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceMirrorWatchdogStallAndToolRearm(t *testing.T) {
	t0 := time.Now()
	w := mirrorWatchdog{timeout: TurnHoldCap, last: t0}
	if w.check(t0) || w.check(t0.Add(TurnHoldCap-time.Second)) {
		t.Fatal("early stall")
	}
	ahead := mirrorWatchdog{timeout: TurnHoldCap, last: t0.Add(5 * time.Second)}
	if ahead.check(t0) {
		t.Fatal("backward clock")
	}
	if !w.check(t0.Add(TurnHoldCap)) {
		t.Fatal("stall missing")
	}
	stall := 50 * time.Millisecond
	w = mirrorWatchdog{timeout: stall, last: t0}
	if w.activity(t0.Add(stall/2), false) || w.check(t0.Add(stall)) {
		t.Fatal("fresh activity flipped")
	}
	t1 := t0.Add(stall/2 + stall)
	if !w.check(t1) {
		t.Fatal("not stalled")
	}
	t2 := t1.Add(4 * stall)
	if !w.activity(t2, false) || w.check(t2.Add(stall/2)) || !w.check(t2.Add(stall)) {
		t.Fatal("tool did not rearm fresh clock")
	}
	if w.activity(t2.Add(2*stall), true) || w.activity(t2.Add(3*stall), false) {
		t.Fatal("final/stray rearmed")
	}
	w.check(t2.Add(10 * stall))
	w.begin(t2.Add(10 * stall))
	if w.activity(t2.Add(11*stall), false) {
		t.Fatal("new turn spurious rearm")
	}
}
func TestSourceMirrorTypingParksAndResumes(t *testing.T) {
	var calls atomic.Uint64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := telegramAt("fixture", srv.URL, srv.Client(), srv.Client())
	e := &mirrorEntry{ctx: ctx, cancel: cancel, notify: make(chan struct{}), dest: mirrorDestination{adapter: a, chat: "c"}, loopWake: make(chan struct{}, 1), tailWake: make(chan struct{}, 1), typingWake: make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() { defer close(done); (&Mirror{}).typing(e, 40*time.Millisecond) }()
	time.Sleep(600 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatal("typing not parked")
	}
	e.setLive(true)
	time.Sleep(10 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatal("typing not immediate", calls.Load())
	}
	time.Sleep(200 * time.Millisecond)
	n := calls.Load()
	if n < 4 || n > 7 {
		t.Fatal(n)
	}
	e.setLive(false)
	time.Sleep(80 * time.Millisecond)
	after := calls.Load()
	time.Sleep(600 * time.Millisecond)
	if calls.Load() != after {
		t.Fatal("typing did not park")
	}
	cancel()
	<-done
}
