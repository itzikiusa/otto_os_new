package ownedcommand

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The protocol is exercised with private pipes and fake original-child
// observation/reap callbacks. No process is started by these worker tests.
type streamChildFixture struct {
	mu        sync.Mutex
	failure   error
	waitError error
	stopGate  <-chan struct{}
	exited    bool
	waits     int
	stops     int
}

func (f *streamChildFixture) observe() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exited, nil
}
func (f *streamChildFixture) stop() error {
	f.mu.Lock()
	f.stops++
	failure, gate := f.failure, f.stopGate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if failure != nil {
		return OwnershipError{failure}
	}
	f.mu.Lock()
	f.exited = true
	f.mu.Unlock()
	return nil
}
func (f *streamChildFixture) wait() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waits++
	return true, f.waitError
}
func streamFixture(t *testing.T, f *streamChildFixture) (*Executor, *Stream, *os.File, *os.File) {
	t.Helper()
	e, err := NewExecutor(context.Background(), ExecutorOptions{Environment: []string{}, TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	input, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	reader, output, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, stderrWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { input.Close(); output.Close(); stderrWriter.Close() })
	lease := &capture{observeFn: f.observe, stopFn: f.stop, waitFn: f.wait}
	stream := e.attachStream(context.Background(), lease, writer, reader, stderr)
	t.Cleanup(func() {
		f.mu.Lock()
		f.failure = nil
		f.mu.Unlock()
		stream.Close(context.Background())
		e.Close(context.Background())
	})
	return e, stream, input, output
}
func TestStreamUnprovedCloseRetainsOriginalAndRetryJoins(t *testing.T) {
	f := &streamChildFixture{failure: syscall.EPERM}
	e, s, _, _ := streamFixture(t, f)
	readDone := make(chan error, 1)
	go func() { var b [1]byte; _, err := s.Stdout.Read(b[:]); readDone <- err }()
	if err := s.Close(context.Background()); !errors.Is(err, syscall.EPERM) {
		t.Fatal(err)
	}
	select {
	case <-readDone:
	case <-time.After(time.Second):
		t.Fatal("Close left a blocked stdout borrower")
	}
	if s.Joined() {
		t.Fatal("unproved owner claimed joined")
	}
	e.mu.Lock()
	retained := len(e.leases) == 1 && len(e.streams) == 1 && e.unproved
	e.mu.Unlock()
	if !retained {
		t.Fatal("unproved original lease forgotten")
	}
	f.mu.Lock()
	if f.waits != 0 {
		t.Fatal("unproved cleanup called Wait", f.waits)
	}
	f.failure = nil
	f.mu.Unlock()
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !s.Joined() {
		t.Fatal("proved retry not joined")
	}
	e.mu.Lock()
	released := len(e.leases) == 0 && len(e.streams) == 0 && !e.unproved
	e.mu.Unlock()
	if !released {
		t.Fatal("joined stream ownership retained")
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.waits != 1 {
		t.Fatal("original child reaped more than once", f.waits)
	}
}
func TestStreamWaitDeadlineDoesNotCancelLifetime(t *testing.T) {
	f := &streamChildFixture{}
	_, s, _, _ := streamFixture(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if err := s.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	f.mu.Lock()
	stops := f.stops
	f.mu.Unlock()
	if stops != 0 || s.Joined() {
		t.Fatal("waiter timeout canceled owned server", stops)
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestExecutorCloseFencesStreamsAndJoinsBlockedStdio(t *testing.T) {
	f := &streamChildFixture{}
	e, s, _, _ := streamFixture(t, f)
	var ended atomic.Int32
	done := make(chan struct{})
	go func() { defer close(done); _, _ = s.Stdin.Write(make([]byte, 2<<20)); ended.Add(1) }()
	if err := e.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream writer did not unblock")
	}
	if ended.Load() != 1 || !s.Joined() {
		t.Fatal("Close failed to join owned IO")
	}
	if _, err := e.StartStream(context.Background(), Command{Program: "must never launch"}); err == nil {
		t.Fatal("late stream admitted")
	}
}
func TestOwnedPipeConsumerCloseIsIdempotentAndFencesReads(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	p := newOwnedPipe(reader)
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err = p.Read(b[:]); !errors.Is(err, os.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}

func TestStreamNaturalExitPreservesQueuedProtocolOutputUntilClose(t *testing.T) {
	f := &streamChildFixture{}
	_, s, _, output := streamFixture(t, f)
	if _, err := output.Write([]byte("final protocol response")); err != nil {
		t.Fatal(err)
	}
	output.Close()
	f.mu.Lock()
	f.exited = true
	f.mu.Unlock()
	if err := s.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(s.Stdout)
	if err != nil || string(b) != "final protocol response" {
		t.Fatal("native exit discarded queued response", string(b), err)
	}
	if s.Joined() {
		t.Fatal("native exit declared domain/IO cleanup complete before Close")
	}
	if err = s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !s.Joined() {
		t.Fatal("closed natural stream not joined")
	}
}

func TestStreamCloseDeadlineRetainsBackgroundAttempt(t *testing.T) {
	gate := make(chan struct{})
	f := &streamChildFixture{stopGate: gate}
	e, s, _, _ := streamFixture(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Millisecond)
	defer cancel()
	err := s.Close(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		close(gate)
		t.Fatal(err)
	}
	if s.Joined() {
		close(gate)
		t.Fatal("waiter deadline fabricated cleanup proof")
	}
	e.mu.Lock()
	retained := len(e.leases) == 1 && len(e.streams) == 1
	e.mu.Unlock()
	if !retained {
		close(gate)
		t.Fatal("in-flight original child forgotten")
	}
	close(gate)
	if err = s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !s.Joined() {
		t.Fatal("background native proof did not join")
	}
}
func TestStreamNonzeroNativeExitIsWaitEvidenceAndCleanClose(t *testing.T) {
	failure := errors.New("native exit status 7")
	f := &streamChildFixture{exited: true, waitError: failure}
	_, s, _, _ := streamFixture(t, f)
	if err := s.Wait(context.Background()); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatal("proved nonzero exit was retained as ownership failure", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 100; i++ {
		if err := s.Close(ctx); err != nil {
			t.Fatal("joined close lost idempotence with expired waiter", err)
		}
	}
}
func TestStreamRejectsInvalidCommandsBeforeAnyLaunch(t *testing.T) {
	e, err := NewExecutor(context.Background(), ExecutorOptions{Environment: []string{}, TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close(context.Background())
	for _, c := range []Command{{}, {Program: "never-exec", Timeout: time.Second}, {Program: "never-exec", IgnoreStderr: true}, {Program: "never-exec", Consume: func(*os.File, *os.File) ([]byte, []byte, error) { t.Fatal("consumer called"); return nil, nil, nil }}} {
		if _, err = e.StartStream(context.Background(), c); err == nil {
			t.Fatal("invalid stream configuration admitted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = e.StartStream(ctx, Command{Program: "never-exec"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
