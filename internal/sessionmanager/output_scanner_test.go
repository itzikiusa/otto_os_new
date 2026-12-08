package sessionmanager

import (
	"context"
	"io"
	"otto/internal/pty"
	"sync"
	"testing"
	"time"
)

type scannerRecord struct {
	mu     sync.Mutex
	chunks []string
	ends   []string
	closed chan struct{}
}

func (s *scannerRecord) OnOutput(id, provider string, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chunks = append(s.chunks, id+":"+provider+":"+string(b))
}
func (s *scannerRecord) OnSessionEnd(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ends = append(s.ends, id)
}

type scannerRead struct {
	chunk []byte
	err   error
}
type scannerSource struct {
	items  chan scannerRead
	once   sync.Once
	closed chan struct{}
}

func (s *scannerSource) Recv(ctx context.Context) ([]byte, error) {
	select {
	case item := <-s.items:
		return item.chunk, item.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *scannerSource) Close() { s.once.Do(func() { close(s.closed) }) }
func TestOutputScannerConsumerWholeChunksLagAndStreamEnd(t *testing.T) {
	scanner := &scannerRecord{}
	source := &scannerSource{items: make(chan scannerRead, 4), closed: make(chan struct{})}
	source.items <- scannerRead{chunk: []byte("first")}
	source.items <- scannerRead{err: &pty.LaggedError{Skipped: 3}}
	source.items <- scannerRead{chunk: []byte("second")}
	source.items <- scannerRead{err: io.EOF}
	consumeScannerOutput(context.Background(), "s", "codex", scanner, source)
	if len(scanner.chunks) != 2 || scanner.chunks[0] != "s:codex:first" || scanner.chunks[1] != "s:codex:second" || len(scanner.ends) != 1 || scanner.ends[0] != "s" {
		t.Fatal(scanner.chunks, scanner.ends)
	}
	select {
	case <-source.closed:
	default:
		t.Fatal("receiver not released")
	}
}
func TestOutputScannerConsumerCancellationJoinsSessionEnd(t *testing.T) {
	scanner := &scannerRecord{}
	source := &scannerSource{items: make(chan scannerRead), closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); consumeScannerOutput(ctx, "s", "claude", scanner, source) }()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("consumer outlived cancellation")
	}
	if len(scanner.chunks) != 0 || len(scanner.ends) != 1 {
		t.Fatal(scanner.chunks, scanner.ends)
	}
}

type closedBufferedSource struct {
	gate   chan struct{}
	items  [][]byte
	closed chan struct{}
	once   sync.Once
}

func (s *closedBufferedSource) Recv(ctx context.Context) ([]byte, error) {
	select {
	case <-s.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// Actual PTY Recv checks cancellation before pending buffered frames.
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if len(s.items) == 0 {
		return nil, io.EOF
	}
	value := s.items[0]
	s.items = s.items[1:]
	return value, nil
}
func (s *closedBufferedSource) Close() { s.once.Do(func() { close(s.closed) }) }
func TestOutputScannerNaturalCloseDrainsQueuedFramesBeforeEnd(t *testing.T) {
	scanner := &scannerRecord{}
	source := &closedBufferedSource{gate: make(chan struct{}), items: [][]byte{[]byte("final reauth"), []byte("final trust")}, closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); consumeScannerOutput(ctx, "s", "claude", scanner, source) }()
	joined := make(chan struct{})
	go func() { defer close(joined); joinScannerOutput(cancel, done) }()
	select {
	case <-ctx.Done():
		t.Fatal("natural-close join prematurely canceled buffered receiver")
	case <-time.After(20 * time.Millisecond):
	}
	close(source.gate)
	select {
	case <-joined:
	case <-time.After(time.Second):
		t.Fatal("natural close failed join")
	}
	if len(scanner.chunks) != 2 || len(scanner.ends) != 1 || scanner.chunks[0] != "s:claude:final reauth" || scanner.chunks[1] != "s:claude:final trust" {
		t.Fatal(scanner.chunks, scanner.ends)
	}
}
func TestOutputScannerInputRejectsReplacementGenerationBeforeNativeEffects(t *testing.T) {
	old, current := &pty.Handle{}, &pty.Handle{}
	m := &Manager{sessions: map[string]*sessionState{"same": {handle: current}}}
	e := m.inputForGeneration(context.Background(), "same", []byte("\r"), old)
	if e == nil || e.Error() != "conflict: shared process has changed" {
		t.Fatal(e)
	}
}
