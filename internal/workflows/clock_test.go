package workflows

import (
	"context"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}
type fakeTimer struct {
	clock          *fakeClock
	at             time.Time
	ch             chan time.Time
	stopped, fired bool
}

func newFakeClock() *fakeClock      { return &fakeClock{now: time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC)} }
func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) NewTimer(d time.Duration) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{clock: c, at: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	if d <= 0 {
		t.fired = true
		t.ch <- c.now
	}
	return t
}
func (t *fakeTimer) C() <-chan time.Time { return t.ch }
func (t *fakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.stopped || t.fired {
		return false
	}
	t.stopped = true
	return true
}
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	for _, t := range c.timers {
		if !t.stopped && !t.fired && !c.now.Before(t.at) {
			t.fired = true
			t.ch <- c.now
		}
	}
}
func (c *fakeClock) hasTimer(d time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.timers {
		if !t.stopped && !t.fired && t.at.Sub(c.now) == d {
			return true
		}
	}
	return false
}
func eventually(t *testing.T, check func() bool) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		if check() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition did not settle")
}
func TestActiveBudgetPauseRetainsConsumedTime(t *testing.T) {
	clock := newFakeClock()
	b := newActiveBudget(context.Background(), clock, 10*time.Second)
	defer b.close()
	eventually(t, func() bool { return clock.hasTimer(10 * time.Second) })
	clock.advance(3 * time.Second)
	resume := b.pause()
	clock.advance(48 * time.Hour)
	select {
	case <-b.ctx.Done():
		t.Fatal("park counted as active time")
	default:
	}
	resume()
	eventually(t, func() bool { return clock.hasTimer(7 * time.Second) })
	clock.advance(6 * time.Second)
	select {
	case <-b.ctx.Done():
		t.Fatal("budget expired too early")
	default:
	}
	clock.advance(time.Second)
	eventually(t, func() bool { return budgetDeadline(b.ctx) })
}

func TestDelayAndApprovalUnsignedParameterRules(t *testing.T) {
	for _, c := range []struct {
		raw  string
		want uint64
	}{{`{}`, 0}, {`{"ms":null}`, 0}, {`{"ms":true}`, 0}, {`{"ms":"2"}`, 0}, {`{"ms":-1}`, 0}, {`{"ms":1.0}`, 0}, {`{"ms":1e0}`, 0}, {`{"ms":4}`, 4}, {`{"ms":18446744073709551615}`, 10000}} {
		got := min(unsignedParam([]byte(c.raw), "ms", 0), uint64(10000))
		if got != c.want {
			t.Fatal(c, got)
		}
	}
	if max(uint64(60), unsignedParam([]byte(`{"timeout_s":-1}`), "timeout_s", 86400)) != 86400 {
		t.Fatal("invalid approval timeout must use24h")
	}
}
