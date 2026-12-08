package telemetrycollector

import (
	"context"
	"otto/internal/processidentity"
	usageSampler "otto/internal/usage/sampler"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// An instance-local manually advanced clock. Real goroutines, service mutexes,
// raw resource reads and consent publication still run; only owned timers move.
type controlledWorkerClock struct {
	mu         sync.Mutex
	now        time.Time
	timers     []*controlledWorkerTimer
	registered chan *controlledWorkerTimer
}
type controlledWorkerTimer struct {
	clock          *controlledWorkerClock
	at             time.Time
	duration       time.Duration
	ch             chan time.Time
	stopped, fired bool
}

func newControlledWorkerClock() *controlledWorkerClock {
	return &controlledWorkerClock{now: time.Unix(1800000000, 0), registered: make(chan *controlledWorkerTimer, 32)}
}
func (c *controlledWorkerClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *controlledWorkerClock) NewTimer(d time.Duration) workerTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &controlledWorkerTimer{clock: c, at: c.now.Add(d), duration: d, ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	c.registered <- t
	return t
}
func (t *controlledWorkerTimer) C() <-chan time.Time { return t.ch }
func (t *controlledWorkerTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.stopped || t.fired {
		return false
	}
	t.stopped = true
	return true
}
func (c *controlledWorkerClock) advance(d time.Duration) {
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
func (c *controlledWorkerClock) nextTimer(t *testing.T) *controlledWorkerTimer {
	t.Helper()
	guard := time.NewTimer(5 * time.Second)
	defer guard.Stop()
	for {
		select {
		case timer := <-c.registered:
			c.mu.Lock()
			stopped := timer.stopped
			c.mu.Unlock()
			if stopped {
				continue
			}
			if timer.duration != time.Second {
				t.Fatalf("worker period = %s, want exact 1s", timer.duration)
			}
			return timer
		case <-guard.C:
			t.Fatal("worker did not register its next owned timer")
			return nil
		}
	}
}
func awaitWorkerReceipt(t *testing.T, receipt <-chan struct{}, boundary string) {
	t.Helper()
	guard := time.NewTimer(5 * time.Second)
	defer guard.Stop()
	select {
	case <-receipt:
	case <-guard.C:
		t.Fatal("worker did not reach " + boundary)
	}
}

type observedResourceFixture struct {
	*rawResourceFixture
	reads atomic.Int32
}

func (f *observedResourceFixture) Snapshot(ctx context.Context, b processidentity.Basic) (usageSampler.ProcessResourceSnapshot, bool, error) {
	f.reads.Add(1)
	return f.rawResourceFixture.Snapshot(ctx, b)
}

func TestWorkerClockDefaultsToActualTimeAndTimer(t *testing.T) {
	s := coreService(t)
	if _, ok := s.workerClock.(realWorkerClock); !ok {
		t.Fatal("constructor did not use actual worker clock")
	}
	before := time.Now()
	if got := s.workerClock.Now(); got.Before(before) {
		t.Fatal("worker clock preceded actual clock", got, before)
	}
	timer := s.workerClock.NewTimer(time.Hour)
	if _, ok := timer.(realWorkerTimer); !ok {
		t.Fatal("default timer is not actual")
	}
	if !timer.Stop() {
		t.Fatal("actual hour timer did not stop")
	}
}
