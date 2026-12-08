package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/state"
)

// Time is owned by one fixture and only the actual approval wait uses it.
// HTTP, credentials, record expiry and the real parent watchdog stay real.
type approvalFixtureClock struct {
	mu         sync.Mutex
	now        time.Time
	timers     map[*approvalFixtureTimer]bool
	registered chan *approvalFixtureTimer
}
type approvalFixtureTimer struct {
	kind  string
	delay time.Duration
	at    time.Time
	fire  func()
}
type approvalFixtureDeadline struct {
	context.Context
	deadline time.Time
	done     chan struct{}
	once     sync.Once
	mu       sync.Mutex
	err      error
}

func (c *approvalFixtureDeadline) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *approvalFixtureDeadline) Done() <-chan struct{}       { return c.done }
func (c *approvalFixtureDeadline) Err() error                  { c.mu.Lock(); defer c.mu.Unlock(); return c.err }
func (c *approvalFixtureDeadline) finish(err error) {
	c.once.Do(func() { c.mu.Lock(); c.err = err; c.mu.Unlock(); close(c.done) })
}
func newApprovalFixtureClock() *approvalFixtureClock {
	return &approvalFixtureClock{now: time.Now(), timers: map[*approvalFixtureTimer]bool{}, registered: make(chan *approvalFixtureTimer, 32)}
}
func (c *approvalFixtureClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *approvalFixtureClock) schedule(kind string, d time.Duration, fire func()) *approvalFixtureTimer {
	c.mu.Lock()
	timer := &approvalFixtureTimer{kind: kind, delay: d, at: c.now.Add(d), fire: fire}
	if d > 0 {
		c.timers[timer] = true
	}
	c.mu.Unlock()
	c.registered <- timer
	if d <= 0 {
		fire()
	}
	return timer
}
func (c *approvalFixtureClock) stop(timer *approvalFixtureTimer) {
	c.mu.Lock()
	delete(c.timers, timer)
	c.mu.Unlock()
}
func (c *approvalFixtureClock) live(timer *approvalFixtureTimer) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.timers[timer]
}
func (c *approvalFixtureClock) liveCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}
func (c *approvalFixtureClock) moveLocked(d time.Duration) []func() {
	c.now = c.now.Add(d)
	var ready []func()
	for timer := range c.timers {
		if !c.now.Before(timer.at) {
			delete(c.timers, timer)
			ready = append(ready, timer.fire)
		}
	}
	return ready
}
func (c *approvalFixtureClock) advance(d time.Duration) {
	if d < 0 {
		panic("approval fixture cannot reverse time")
	}
	c.mu.Lock()
	ready := c.moveLocked(d)
	c.mu.Unlock()
	for _, fire := range ready {
		fire()
	}
}
func (c *approvalFixtureClock) advanceRegistered(timer *approvalFixtureTimer) bool {
	// A source event may have cancelled this registration during the DB checks.
	// Never advance time using a stale timer; move and test liveness atomically.
	c.mu.Lock()
	if !c.timers[timer] {
		c.mu.Unlock()
		return false
	}
	ready := c.moveLocked(max(timer.at.Sub(c.now), 0))
	c.mu.Unlock()
	for _, fire := range ready {
		fire()
	}
	return true
}
func (c *approvalFixtureClock) WithTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	wait := &approvalFixtureDeadline{Context: parent, done: make(chan struct{})}
	timer := c.schedule("receive", d, func() { wait.finish(context.DeadlineExceeded) })
	wait.deadline = timer.at
	parentJoined := make(chan struct{})
	stopParent := context.AfterFunc(parent, func() { defer close(parentJoined); c.stop(timer); wait.finish(parent.Err()) })
	var cancelOnce sync.Once
	return wait, func() {
		cancelOnce.Do(func() {
			if !stopParent() {
				<-parentJoined
			}
			c.stop(timer)
			wait.finish(context.Canceled)
		})
	}
}
func (c *approvalFixtureClock) Sleep(ctx context.Context, d time.Duration) error {
	done := make(chan struct{})
	timer := c.schedule("sleep", d, func() { close(done) })
	defer c.stop(timer)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

// Observe without rewriting the request. Every real invoke keeps wait_seconds15.
func observeApprovalWait15(t *testing.T, r *http.Request) {
	t.Helper()
	if r.URL.Path != "/api/v1/mcp/otto-tools/invoke" {
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Error(err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var request struct {
		Wait *uint64 `json:"wait_seconds"`
	}
	if err := json.Unmarshal(raw, &request); err != nil || request.Wait == nil || *request.Wait != 15 {
		t.Error("real stdio invocation changed declared wait_seconds15")
	}
}
func assertActualPendingApproval(t *testing.T, store *state.Store, tool, session string) {
	t.Helper()
	var count int
	if err := store.Reader.QueryRow(`SELECT count(*) FROM mcp_approvals WHERE tool=? AND requested_by_session_id=? AND status='pending'`, tool, session).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("virtual deadline advanced without exactly one actual pending approval: %d", count)
	}
}
func approvalResponseIsPending(raw string) bool {
	decoder := json.NewDecoder(strings.NewReader(raw))
	for {
		var frame struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := decoder.Decode(&frame); err != nil {
			return false
		}
		for _, content := range frame.Result.Content {
			var envelope struct {
				Decision string `json:"decision"`
			}
			if json.Unmarshal([]byte(content.Text), &envelope) == nil && envelope.Decision == "pending_approval" {
				return true
			}
		}
	}
}
func runMCPWithApprovalClock(t *testing.T, clock *approvalFixtureClock, parent context.Context, execute func(context.Context) (string, error), assertPending func()) string {
	t.Helper()
	ctx, cancel := context.WithCancel(parent)
	type result struct {
		value string
		err   error
	}
	done := make(chan result, 1)
	go func() { value, err := execute(ctx); done <- result{value, err} }()
	joined := false
	defer func() {
		cancel()
		if !joined {
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Error("approval fixture failed to cancel/join actual stdio run")
			}
		}
	}()
	started := clock.Now()
	ticks := 0
	for {
		select {
		case result := <-done:
			joined = true
			if result.err != nil {
				t.Fatal(result.err)
			}
			elapsed := clock.Now().Sub(started)
			pending := approvalResponseIsPending(result.value)
			if pending && (elapsed != 15*time.Second || ticks != 3) {
				t.Fatalf("pending approval did not use its full virtual15 deadline: elapsed=%s ticks=%d", elapsed, ticks)
			}
			if !pending && (elapsed != 0 || ticks != 0) {
				t.Fatalf("nonpending response unexpectedly consumed approval time: elapsed=%s ticks=%d", elapsed, ticks)
			}
			if clock.liveCount() != 0 {
				t.Fatal("approval run leaked a virtual timer")
			}
			return result.value
		case timer := <-clock.registered:
			if !clock.live(timer) {
				continue
			}
			if timer.kind != "receive" || timer.delay != 5*time.Second {
				t.Fatalf("approval algorithm changed bounded receive tick: kind=%s delay=%s", timer.kind, timer.delay)
			}
			assertPending()
			if clock.Now().Sub(started)+timer.delay > 15*time.Second {
				t.Fatal("approval wait reset or exceeded its declared deadline")
			}
			if clock.advanceRegistered(timer) {
				ticks++
			}
		case <-parent.Done():
			t.Fatal("real parent watchdog expired", parent.Err())
		}
	}
}

func TestApprovalFixtureClockKeepsFullDeadlineAndCancellation(t *testing.T) {
	clock := newApprovalFixtureClock()
	start := clock.Now()
	wait, cancel := clock.WithTimeout(context.Background(), 15*time.Second)
	deadline, ok := wait.Deadline()
	if !ok || deadline.Sub(start) != 15*time.Second {
		t.Fatal("virtual timeout shortened the declared budget")
	}
	clock.advance(14999 * time.Millisecond)
	select {
	case <-wait.Done():
		t.Fatal("approval expired before its full deadline")
	default:
	}
	clock.advance(time.Millisecond)
	select {
	case <-wait.Done():
	default:
		t.Fatal("approval did not expire at its full deadline")
	}
	if !errors.Is(wait.Err(), context.DeadlineExceeded) {
		t.Fatal("virtual expiry lost deadline cause", wait.Err())
	}
	cancel()
	cancel()
	if clock.liveCount() != 0 {
		t.Fatal("expired timer retained")
	}
	clock = newApprovalFixtureClock()
	parent, stop := context.WithCancel(context.Background())
	wait, cancel = clock.WithTimeout(parent, 15*time.Second)
	stop()
	select {
	case <-wait.Done():
	case <-time.After(time.Second):
		t.Fatal("owner cancellation failed to wake virtual wait")
	}
	cancel()
	if !errors.Is(wait.Err(), context.Canceled) || clock.liveCount() != 0 {
		t.Fatal("owner cancellation lost cause or timer ownership", wait.Err())
	}
}
func TestApprovalFixtureClockSleepRetainsRemainingTick(t *testing.T) {
	clock := newApprovalFixtureClock()
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { done <- clock.Sleep(ctx, 300*time.Millisecond) }()
	select {
	case timer := <-clock.registered:
		if timer.kind != "sleep" || timer.delay != 300*time.Millisecond {
			t.Fatal("remaining tick changed")
		}
	case <-time.After(time.Second):
		t.Fatal("remaining-tick sleep never registered")
	}
	clock.advance(299 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("remaining tick completed early")
	default:
	}
	clock.advance(time.Millisecond)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("remaining tick did not finish")
	}
	if clock.liveCount() != 0 {
		t.Fatal("remaining tick timer leaked")
	}
}
