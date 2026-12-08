//go:build darwin || linux

package codexapp

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// The lease is acquired by the single real pipe writer, after dequeue, and
// released exactly once after the write attempt. It never spans the RPC reply.
// Existing Call remains unguarded for initialization and read-only metadata.
type leasedCaller interface {
	CallChecked(context.Context, string, any, any, func(context.Context) (func(), error)) error
}

func requireLeasedCaller(t *testing.T, c *Client) leasedCaller {
	t.Helper()
	api, ok := any(c).(leasedCaller)
	if !ok {
		t.Fatal("native controls have no writer-time authorization lease on the actual stdio Client")
	}
	return api
}

func TestClientWriteLeaseIsAcquiredAfterDequeueAndRevocationWritesNoFrame(t *testing.T) {
	c, _ := openTestClient(t, "")
	api := requireLeasedCaller(t, c)
	entered, release := make(chan struct{}), make(chan struct{})
	var acquired, released atomic.Int32
	first := make(chan error, 1)
	go func() {
		first <- api.CallChecked(callContext(t), "test/echo", map[string]string{"value": "first"}, nil, func(ctx context.Context) (func(), error) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return func() { released.Add(1) }, nil
		})
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("real writer never acquired the first lease")
	}
	denied := errors.New("room authority revoked while queued")
	var revoked atomic.Bool
	second := make(chan error, 1)
	go func() {
		second <- api.CallChecked(callContext(t), "test/echo", map[string]string{"value": "must-not-arrive"}, nil, func(context.Context) (func(), error) {
			acquired.Add(1)
			if revoked.Load() {
				return nil, denied
			}
			return func() {}, nil
		})
	}()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for len(c.writes) == 0 {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("second native operation was not queued behind the writer")
		}
	}
	if acquired.Load() != 0 {
		t.Fatal("authorization ran at caller enqueue time instead of actual pipe writer time")
	}
	revoked.Store(true)
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, denied) {
		t.Fatalf("revoked queued frame was delivered: %v", err)
	} else {
		var uncertain *DeliveryError
		if errors.As(err, &uncertain) {
			t.Fatal("prewrite denial was incorrectly reported as uncertain delivery")
		}
	}
	if acquired.Load() != 1 || released.Load() != 1 {
		t.Fatalf("lease ownership mismatch: second acquired=%d first released=%d", acquired.Load(), released.Load())
	}
	var echo struct {
		Value string `json:"value"`
	}
	if err := c.Call(callContext(t), "test/echo", map[string]string{"value": "still-owned"}, &echo); err != nil || echo.Value != "still-owned" {
		t.Fatalf("prewrite rejection killed or desynchronized native process: %+v %v", echo, err)
	}
}

func TestClientWriteLeaseReleasesBeforeWaitingForNativeReply(t *testing.T) {
	c, _ := openTestClient(t, "")
	api := requireLeasedCaller(t, c)
	released := make(chan struct{})
	var count atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- api.CallChecked(ctx, "test/cancelled-call", map[string]string{}, nil, func(context.Context) (func(), error) { return func() { count.Add(1); close(released) }, nil })
	}()
	message := nextMessage(t, c)
	if message.Method != "test/callSeen" {
		t.Fatalf("real peer did not observe guarded frame: %+v", message)
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("write lease held across native RPC reply; room/lifecycle changes would deadlock")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("inflight guarded cancellation lost cause: %v", err)
	} else {
		var uncertain *DeliveryError
		if !errors.As(err, &uncertain) {
			t.Fatal("written request cancellation lost uncertain-delivery marker")
		}
	}
	if count.Load() != 1 {
		t.Fatal("write lease released more than once")
	}
	if err := c.Call(callContext(t), "test/echo", map[string]string{"value": "next"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestClientCloseCancelsAndJoinsWriterLeaseAcquisition(t *testing.T) {
	c, _ := openTestClient(t, "")
	api := requireLeasedCaller(t, c)
	entered, acquisitionDone := make(chan struct{}), make(chan struct{})
	request := make(chan error, 1)
	go func() {
		request <- api.CallChecked(context.Background(), "test/echo", map[string]string{}, nil, func(ctx context.Context) (func(), error) {
			close(entered)
			defer close(acquisitionDone)
			<-ctx.Done()
			return nil, ctx.Err()
		})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("writer did not enter cancellable authorization")
	}
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close could not cancel and join a writer waiting on authority")
	}
	select {
	case <-acquisitionDone:
	default:
		t.Fatal("Close returned before authority acquisition joined")
	}
	if err := <-request; err == nil {
		t.Fatal("closed guarded call reported native success")
	}
}

func TestClientWriteLeaseFailureDoesNotRunReleaseOrKillConnection(t *testing.T) {
	c, _ := openTestClient(t, "")
	api := requireLeasedCaller(t, c)
	denied := errors.New("role revoked")
	var releaseCount atomic.Int32
	err := api.CallChecked(callContext(t), "test/echo", map[string]string{}, nil, func(context.Context) (func(), error) { return func() { releaseCount.Add(1) }, denied })
	if !errors.Is(err, denied) || releaseCount.Load() != 0 {
		t.Fatalf("failed acquisition transferred lease ownership: count=%d err=%v", releaseCount.Load(), err)
	}
	if err := c.Call(callContext(t), "test/echo", map[string]string{"value": "after-denial"}, nil); err != nil {
		t.Fatal(err)
	}
}
