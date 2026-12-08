//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"otto/internal/pty"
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
func (c *ownedPTYClock) timer(d time.Duration) pty.KillTimer {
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
	if timer.duration != pty.KillGrace || pty.KillGrace != 2*time.Second {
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
