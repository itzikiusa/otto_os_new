package usage

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

type ownerFixtureStream struct {
	mu                   sync.Mutex
	in                   io.WriteCloser
	out, errout          io.ReadCloser
	outWriter, errWriter *io.PipeWriter
	gate                 chan struct{}
	wait                 chan struct{}
	once                 sync.Once
	terms, closes        int
	joined               bool
}

func makeOwnerFixture() *ownerFixtureStream {
	a, b := io.Pipe()
	c, d := io.Pipe()
	e, f := io.Pipe()
	_ = e.Close()
	return &ownerFixtureStream{in: f, out: a, outWriter: b, errout: c, errWriter: d, gate: make(chan struct{}), wait: make(chan struct{})}
}
func (f *ownerFixtureStream) Input() io.WriteCloser      { return f.in }
func (f *ownerFixtureStream) Output() io.ReadCloser      { return f.out }
func (f *ownerFixtureStream) ErrorOutput() io.ReadCloser { return f.errout }
func (f *ownerFixtureStream) PID() int                   { return 42 }
func (f *ownerFixtureStream) RequestTermination() error {
	f.mu.Lock()
	f.terms++
	f.mu.Unlock()
	return nil
}
func (f *ownerFixtureStream) Wait(context.Context) error { <-f.wait; return nil }
func (f *ownerFixtureStream) Close(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	_ = f.out.Close()
	_ = f.errout.Close()
	select {
	case <-f.gate:
		f.joined = true
		f.once.Do(func() { _ = f.outWriter.Close(); _ = f.errWriter.Close(); close(f.wait) })
		return nil
	default:
		return errors.New("original native group remains unproved")
	}
}
func (f *ownerFixtureStream) Joined() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.joined }

type ownerFixtureExecutor struct {
	mu     sync.Mutex
	closed int
	stream *ownerFixtureStream
}

func (e *ownerFixtureExecutor) Close(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.stream.Joined() {
		return errors.New("executor closed before native join")
	}
	e.closed++
	return nil
}
func TestOwnedSidecarStopRetainsOriginalUntilPositiveJoin(t *testing.T) {
	stream := makeOwnerFixture()
	executor := &ownerFixtureExecutor{stream: stream}
	cleaned := make(chan struct{})
	p, err := newOwnedSidecarProcess(stream, executor, func() error { close(cleaned); return nil }, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- p.Stop(ctx) }()
	deadline := time.Now().Add(time.Second)
	for {
		stream.mu.Lock()
		calls := stream.closes
		stream.mu.Unlock()
		if calls > 0 {
			break
		}
		if time.Now().After(deadline) {
			close(stream.gate)
			t.Fatal("Stop never reached original close")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case err := <-done:
		close(stream.gate)
		t.Fatalf("Stop discarded unproved original: %v", err)
	case <-cleaned:
		close(stream.gate)
		t.Fatal("scratch removed before join")
	default:
	}
	executor.mu.Lock()
	closed := executor.closed
	executor.mu.Unlock()
	if closed != 0 {
		close(stream.gate)
		t.Fatal("executor closed before join")
	}
	close(stream.gate)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("same original close was not retried to join")
	}
	if p.Alive() {
		t.Fatal("joined server reported alive")
	}
	if p.PID() != 42 {
		t.Fatal(p.PID())
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	stream.mu.Lock()
	terms := stream.terms
	stream.mu.Unlock()
	if terms != 1 {
		t.Fatalf("graceful TERM requests=%d", terms)
	}
	executor.mu.Lock()
	closed = executor.closed
	executor.mu.Unlock()
	if closed != 1 {
		t.Fatalf("executor close count=%d", closed)
	}
	select {
	case <-cleaned:
	default:
		t.Fatal("joined scratch not released")
	}
}
func TestOwnedSidecarGracefulExitPrecedesEscalation(t *testing.T) {
	stream := makeOwnerFixture()
	executor := &ownerFixtureExecutor{stream: stream}
	p, err := newOwnedSidecarProcess(stream, executor, func() error { return nil }, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.Stop(context.Background()) }()
	deadline := time.Now().Add(time.Second)
	for {
		stream.mu.Lock()
		terms, closes := stream.terms, stream.closes
		stream.mu.Unlock()
		if terms == 1 {
			if closes != 0 {
				close(stream.gate)
				t.Fatal("graceful period skipped")
			}
			break
		}
		if time.Now().After(deadline) {
			close(stream.gate)
			t.Fatal("no graceful request")
		}
		time.Sleep(time.Millisecond)
	}
	close(stream.gate)
	stream.once.Do(func() { _ = stream.outWriter.Close(); _ = stream.errWriter.Close(); close(stream.wait) })
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("natural completion did not finish Stop")
	}
}
