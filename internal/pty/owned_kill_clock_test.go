//go:build (darwin || linux) && cgo

package pty

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type ownedKillTimer struct {
	duration time.Duration
	fired    chan time.Time
	stopped  atomic.Bool
	once     sync.Once
}

func (t *ownedKillTimer) C() <-chan time.Time { return t.fired }
func (t *ownedKillTimer) Stop() bool          { return t.stopped.CompareAndSwap(false, true) }
func (t *ownedKillTimer) release(at time.Time) {
	t.once.Do(func() {
		if !t.stopped.Load() {
			t.fired <- at
		}
	})
}

type ownedPTYClock struct {
	mu         sync.Mutex
	now        time.Time
	closed     bool
	timers     []*ownedKillTimer
	registered chan *ownedKillTimer
}

func newOwnedPTYClock() *ownedPTYClock {
	return &ownedPTYClock{now: time.Now(), registered: make(chan *ownedKillTimer, 16)}
}
func (c *ownedPTYClock) timer(d time.Duration) KillTimer {
	timer := &ownedKillTimer{duration: d, fired: make(chan time.Time, 1)}
	c.mu.Lock()
	c.timers = append(c.timers, timer)
	closed, now := c.closed, c.now
	c.mu.Unlock()
	if closed {
		timer.release(now.Add(d))
	} else {
		c.registered <- timer
	}
	return timer
}
func (c *ownedPTYClock) advanceGrace(t *testing.T) {
	t.Helper()
	var timer *ownedKillTimer
	select {
	case timer = <-c.registered:
	case <-time.After(5 * time.Second):
		t.Fatal("native kill did not register owned grace timer")
	}
	if timer.duration != KillGrace || KillGrace != 2*time.Second {
		t.Fatalf("native source grace changed: %s", timer.duration)
	}
	c.mu.Lock()
	c.now = c.now.Add(timer.duration)
	now := c.now
	c.mu.Unlock()
	timer.release(now)
}
func (c *ownedPTYClock) current() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

// Test cleanup releases every pending/future timer before fixture teardown;
// assertion failure must never strand the original private native child.
func (c *ownedPTYClock) close() {
	c.mu.Lock()
	c.closed = true
	timers := append([]*ownedKillTimer(nil), c.timers...)
	now := c.now
	c.mu.Unlock()
	for _, timer := range timers {
		timer.release(now.Add(timer.duration))
	}
}

func (c *ownedPTYClock) advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d < 0 {
		panic("owned PTY clock cannot move backward")
	}
	c.now = c.now.Add(d)
	return c.now
}

func TestLocalLifecycleClocksNeverEnterHolderCommandWire(t *testing.T) {
	clock := newOwnedPTYClock()
	defer clock.close()
	raw, err := json.Marshal(CommandSpec{Program: "fixture", NowSource: clock.current, KillTimerSource: clock.timer})
	if err != nil || string(raw) != `{"program":"fixture","args":[],"cwd":null,"env":[]}` {
		t.Fatalf("local timer DI changed source command wire: %s %v", raw, err)
	}
}

func TestOwnedClockAbandonmentCleanupStillJoinsActualPrivateNativeChild(t *testing.T) {
	clock := newOwnedPTYClock()
	defer clock.close()
	dir := t.TempDir()
	h, err := SpawnSized(CommandSpec{Program: "/bin/sh", Args: []string{"-c", `trap '' HUP TERM; printf 'READY\n'; while IFS= read -r line; do :; done`}, CWD: &dir, KillTimerSource: clock.timer}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	waitTail(t, h, "READY")
	if err = h.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case timer := <-clock.registered:
		if timer.duration != KillGrace {
			t.Fatal(timer.duration)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("owned cleanup fixture failed to register grace")
	}
	clock.close()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if _, err = h.Wait(ctx); err != nil || !h.HasExited() {
		t.Fatalf("clock cleanup stranded real native child: %v", err)
	}
}
