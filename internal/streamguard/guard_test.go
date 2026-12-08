package streamguard

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRecheckDueMatchesSourceIntervalAndSaturatingClock(t *testing.T) {
	start := time.Now()
	if !RecheckDue(nil, start) || RecheckDue(&start, start) || RecheckDue(&start, start.Add(999*time.Millisecond)) || !RecheckDue(&start, start.Add(GuardRecheck)) || RecheckDue(&start, start.Add(-time.Second)) {
		t.Fatal("source interval mismatch")
	}
	var last *time.Time
	checks := 0
	for i := 0; i < 1000; i++ {
		now := start.Add(time.Duration(i) * 900 * time.Microsecond)
		if RecheckDue(last, now) {
			checks++
			last = &now
		}
	}
	if checks != 1 {
		t.Fatal(checks)
	}
}
func TestGuardedBodyChecksBeforeAnyReadAndStreamsOnceWhenAllowed(t *testing.T) {
	deniedBody := &countedBody{Reader: strings.NewReader("secret")}
	guard, e := GuardBody(context.Background(), deniedBody, func(context.Context) bool { return false })
	if e != nil {
		t.Fatal(e)
	}
	bytes, e := io.ReadAll(guard)
	if e != nil || len(bytes) != 0 || deniedBody.reads.Load() != 0 {
		t.Fatal(string(bytes), e, deniedBody.reads.Load())
	}
	guard.Close()
	var checks atomic.Int32
	allowedBody := &countedBody{Reader: strings.NewReader("payload")}
	guard, e = GuardBody(context.Background(), allowedBody, func(context.Context) bool { checks.Add(1); return true })
	if e != nil {
		t.Fatal(e)
	}
	bytes, e = io.ReadAll(guard)
	guard.Close()
	if e != nil || string(bytes) != "payload" || checks.Load() != 1 {
		t.Fatal(string(bytes), e, checks.Load())
	}
	if _, e = GuardBody(context.Background(), io.NopCloser(strings.NewReader("x")), nil); e == nil {
		t.Fatal("missing policy accepted")
	}
}

type countedBody struct {
	*strings.Reader
	reads, closes atomic.Int32
}

func (b *countedBody) Read(p []byte) (int, error) { b.reads.Add(1); return b.Reader.Read(p) }
func (b *countedBody) Close() error               { b.closes.Add(1); return nil }

type blockingBody struct {
	entered chan struct{}
	closed  chan struct{}
	once    sync.Once
	reads   atomic.Int32
}

func (b *blockingBody) Read([]byte) (int, error) {
	b.reads.Add(1)
	select {
	case b.entered <- struct{}{}:
	default:
	}
	<-b.closed
	return 0, io.EOF
}
func (b *blockingBody) Close() error { b.once.Do(func() { close(b.closed) }); return nil }
func TestIdleRevocationClosesAndJoinsPendingBodyRead(t *testing.T) {
	b := &blockingBody{entered: make(chan struct{}, 1), closed: make(chan struct{})}
	var granted atomic.Bool
	granted.Store(true)
	var checks atomic.Int32
	guard, e := GuardBody(context.Background(), b, func(context.Context) bool { checks.Add(1); return granted.Load() })
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { _, e := io.ReadAll(guard); done <- e }()
	select {
	case <-b.entered:
	case <-time.After(time.Second):
		t.Fatal("body never read")
	}
	granted.Store(false)
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("idle grant was not rechecked")
	}
	guard.Close()
	if checks.Load() != 2 || b.reads.Load() != 1 {
		t.Fatal(checks.Load(), b.reads.Load())
	}
	select {
	case <-b.closed:
	default:
		t.Fatal("underlying body not retired")
	}
}
func TestCloseCancelsPendingAuthorizationAndPropagatesBodyErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	left := make(chan struct{})
	guard, e := GuardBody(ctx, io.NopCloser(strings.NewReader("secret")), func(ctx context.Context) bool { close(entered); defer close(left); <-ctx.Done(); return false })
	if e != nil {
		t.Fatal(e)
	}
	readDone := make(chan struct{})
	go func() { defer close(readDone); _, _ = io.ReadAll(guard) }()
	<-entered
	closeDone := make(chan struct{})
	go func() { guard.Close(); close(closeDone) }()
	select {
	case <-closeDone:
	case <-time.After(time.Second):
		t.Fatal("Close did not cancel and join policy")
	}
	select {
	case <-left:
	default:
		t.Fatal("Close returned before authorization")
	}
	<-readDone
	sentinel := errors.New("synthetic body failure")
	guard, e = GuardBody(context.Background(), errorBody{sentinel}, func(context.Context) bool { return true })
	if e != nil {
		t.Fatal(e)
	}
	_, e = io.ReadAll(guard)
	guard.Close()
	if !errors.Is(e, sentinel) {
		t.Fatal(e)
	}
}

type errorBody struct{ err error }

func (b errorBody) Read([]byte) (int, error) { return 0, b.err }
func (b errorBody) Close() error             { return nil }
