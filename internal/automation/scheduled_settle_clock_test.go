package automation

import (
	"context"
	"sync"
	"testing"
	"time"

	"otto/internal/chronotime"
)

type settleWaitRequest struct {
	duration, due time.Duration
	ready         chan struct{}
}
type settleClock struct {
	mu       sync.Mutex
	now      time.Duration
	active   map[*settleWaitRequest]bool
	pending  chan *settleWaitRequest
	stopped  chan struct{}
	stopOnce sync.Once
}

func newSettleClock() *settleClock {
	return &settleClock{active: map[*settleWaitRequest]bool{}, pending: make(chan *settleWaitRequest, 16), stopped: make(chan struct{})}
}
func (c *settleClock) wait(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-c.stopped:
		return false
	default:
	}
	c.mu.Lock()
	request := &settleWaitRequest{duration: d, due: c.now + d, ready: make(chan struct{})}
	c.active[request] = true
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.active, request); c.mu.Unlock() }()
	select {
	case c.pending <- request:
	case <-ctx.Done():
		return false
	case <-c.stopped:
		return false
	}
	select {
	case <-request.ready:
		return true
	case <-ctx.Done():
		return false
	case <-c.stopped:
		return false
	}
}
func (c *settleClock) next(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case request := <-c.pending:
		if request.duration != d {
			t.Fatalf("settlement wait %s want exact %s", request.duration, d)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("actual settlement did not register its owned wait")
	}
}
func (c *settleClock) advance(d time.Duration) {
	if d < 0 {
		panic("negative fixture clock advancement")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now += d
	for request := range c.active {
		if request.due <= c.now {
			delete(c.active, request)
			close(request.ready)
		}
	}
}
func (c *settleClock) stop() { c.stopOnce.Do(func() { close(c.stopped) }) }
func settleStillWaiting(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
		t.Fatal("settlement completed before its owned source deadline")
	default:
	}
}

func driveTransientSettleFault(t *testing.T, clock *settleClock, witness *settleAttemptWitness, done <-chan struct{}) {
	t.Helper()
	clock.next(t, 200*time.Millisecond)
	if witness.Load() != 1 {
		t.Fatal("first actual failed cursor write missing", witness.Load())
	}
	clock.advance(200*time.Millisecond - time.Nanosecond)
	if witness.Load() != 1 {
		t.Fatal("retry ran before first source boundary", witness.Load())
	}
	settleStillWaiting(t, done)
	clock.advance(time.Nanosecond)
	clock.next(t, 400*time.Millisecond)
	if witness.Load() != 2 {
		t.Fatal("second actual failed cursor write missing", witness.Load())
	}
	clock.advance(100 * time.Millisecond) // Original observation point: logical300ms.
	settleStillWaiting(t, done)
}
func drivePersistentSettleFault(t *testing.T, clock *settleClock, witness *settleAttemptWitness, done <-chan struct{}) {
	t.Helper()
	for index, duration := range []time.Duration{200 * time.Millisecond, 400 * time.Millisecond, 600 * time.Millisecond, 800 * time.Millisecond, time.Second} {
		clock.next(t, duration)
		if witness.Load() != int32(index+1) {
			t.Fatal("real trigger-backed attempt count", witness.Load(), index+1)
		}
		clock.advance(duration - time.Nanosecond)
		if witness.Load() != int32(index+1) {
			t.Fatal("cursor retry happened before complete source wait", witness.Load())
		}
		settleStillWaiting(t, done)
		clock.advance(time.Nanosecond)
	}
	clock.next(t, 2*time.Second)
	if witness.Load() != 5 {
		t.Fatal("hold began without five actual failed writes", witness.Load())
	}
	clock.advance(500 * time.Millisecond) // Original observation point: logical3.5s.
	settleStillWaiting(t, done)
}

func TestScheduledSettleCancellationKeepsFinalDurableAttempt(t *testing.T) {
	s, task, witness := scheduledSettleFault(t)
	clock := newSettleClock()
	s.settleWait = clock.wait
	served, err := chronotime.ParseRFC3339("2099-10-05T10:02:00Z")
	must(t, err)
	done := make(chan struct{})
	go func() { defer close(done); s.settle(task, "ok", served) }()
	defer func() {
		_, _ = s.o.Tasks.store.Writer.Exec(`DROP TRIGGER IF EXISTS settle_fault`)
		clock.stop()
		<-done
	}()
	clock.next(t, 200*time.Millisecond)
	if witness.Load() != 1 {
		t.Fatal("initial actual cursor fault missing")
	}
	_, err = s.o.Tasks.store.Writer.Exec(`DROP TRIGGER settle_fault`)
	must(t, err)
	// Service cancellation interrupts its wait; the accepted final cursor write
	// still uses its original noncancelled persistence context. Join this caller.
	s.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled settlement wait/caller did not join")
	}
	row, err := s.o.Tasks.Get(context.Background(), task.ID)
	must(t, err)
	if row.LastRunAt == nil || *row.LastRunAt != served.RFC3339() || witness.Load() != 1 {
		t.Fatal("cancellation lost accepted final durable cursor", row, witness.Load())
	}
	clock.mu.Lock()
	elapsed, active := clock.now, len(clock.active)
	clock.mu.Unlock()
	if elapsed != 0 || active != 0 {
		t.Fatal("cancellation required fake-time advance or retained a wait", elapsed, active)
	}
}
