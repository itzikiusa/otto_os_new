package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/identity"
	"sync"
	"time"
)

// Clock is a timer boundary for deterministic lifecycle tests. Nil selects real
// monotonic time; it never changes a workflow's wire timeout or run budget.
type Clock interface {
	Now() time.Time
	NewTimer(time.Duration) Timer
}
type Timer interface {
	C() <-chan time.Time
	Stop() bool
}
type realClock struct{}
type realTimer struct{ timer *time.Timer }

func (realClock) Now() time.Time                 { return time.Now() }
func (realClock) NewTimer(d time.Duration) Timer { return realTimer{time.NewTimer(d)} }
func (t realTimer) C() <-chan time.Time          { return t.timer.C }
func (t realTimer) Stop() bool                   { return t.timer.Stop() }
func sleep(ctx context.Context, c Clock, d time.Duration) error {
	timer := c.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C():
		return nil
	}
}

// activeBudget is shared by a top-level node and loop children. Its single
// owned timer wakes on pause/resume; parked approvals do not poll idle time.
type activeBudget struct {
	actor            *identity.User
	runInput         json.RawMessage
	progress         *workflowProgress
	provider         string
	providerResolved bool
	clock            Clock
	mu               sync.Mutex
	deadline         time.Time
	paused           bool
	pausedAt         time.Time
	wake             chan struct{}
	ctx              context.Context
	cancel           context.CancelCauseFunc
	done             chan struct{}
}

func newActiveBudget(parent context.Context, clock Clock, d time.Duration) *activeBudget {
	ctx, cancel := context.WithCancelCause(parent)
	b := &activeBudget{clock: clock, deadline: clock.Now().Add(d), wake: make(chan struct{}, 1), ctx: ctx, cancel: cancel, done: make(chan struct{})}
	go b.watch()
	return b
}
func (b *activeBudget) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}
func (b *activeBudget) watch() {
	defer close(b.done)
	for {
		b.mu.Lock()
		paused := b.paused
		remaining := b.deadline.Sub(b.clock.Now())
		b.mu.Unlock()
		if paused {
			select {
			case <-b.ctx.Done():
				return
			case <-b.wake:
				continue
			}
		}
		if remaining <= 0 {
			b.mu.Lock()
			expired := !b.paused && !b.clock.Now().Before(b.deadline)
			b.mu.Unlock()
			if expired {
				b.cancel(context.DeadlineExceeded)
				return
			}
			continue
		}
		timer := b.clock.NewTimer(remaining)
		select {
		case <-b.ctx.Done():
			timer.Stop()
			return
		case <-b.wake:
			timer.Stop()
		case <-timer.C():
		}
	}
}
func (b *activeBudget) pause() func() {
	b.mu.Lock()
	b.paused = true
	b.pausedAt = b.clock.Now()
	b.mu.Unlock()
	b.signal()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			if b.paused {
				b.deadline = b.deadline.Add(b.clock.Now().Sub(b.pausedAt))
				b.paused = false
			}
			b.mu.Unlock()
			b.signal()
		})
	}
}
func (b *activeBudget) close()                { b.cancel(context.Canceled); <-b.done }
func budgetDeadline(ctx context.Context) bool { return context.Cause(ctx) == context.DeadlineExceeded }
