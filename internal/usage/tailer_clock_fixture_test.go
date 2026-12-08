package usage

import (
	"otto/internal/usage/tailer"
	"sync"
	"testing"
	"time"
)

type usageClock struct {
	mu         sync.Mutex
	now        time.Time
	active     map[*usageTimer]bool
	registered chan *usageTimer
}
type usageTimer struct {
	clock    *usageClock
	duration time.Duration
	due      time.Time
	channel  chan time.Time
}

func newUsageClock() *usageClock {
	return &usageClock{now: time.Now(), active: map[*usageTimer]bool{}, registered: make(chan *usageTimer, 32)}
}
func (c *usageClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *usageClock) NewTimer(d time.Duration) tailer.Timer {
	c.mu.Lock()
	timer := &usageTimer{clock: c, duration: d, due: c.now.Add(d), channel: make(chan time.Time, 1)}
	if d <= 0 {
		timer.channel <- c.now
	} else {
		c.active[timer] = true
	}
	c.mu.Unlock()
	c.registered <- timer
	return timer
}
func (t *usageTimer) C() <-chan time.Time { return t.channel }
func (t *usageTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	active := t.clock.active[t]
	delete(t.clock.active, t)
	return active
}
func (c *usageClock) advance(d time.Duration) {
	if d < 0 {
		panic("negative fixture clock advance")
	}
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var due []*usageTimer
	for timer := range c.active {
		if !timer.due.After(now) {
			delete(c.active, timer)
			due = append(due, timer)
		}
	}
	c.mu.Unlock()
	for _, timer := range due {
		timer.channel <- now
	}
}
func (c *usageClock) next(t *testing.T, d time.Duration) *usageTimer {
	t.Helper()
	select {
	case timer := <-c.registered:
		if timer.duration != d {
			t.Fatalf("owned timer duration %s want %s", timer.duration, d)
		}
		return timer
	case <-time.After(8 * time.Second):
		t.Fatal("owned usage timer was not registered")
		return nil
	}
}
func (c *usageClock) activeCount() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.active) }
