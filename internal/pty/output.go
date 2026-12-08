package pty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
)

const OutputCapacity = 1024

var ErrOutputClosed = io.EOF

type LaggedError struct{ Skipped uint64 }

func (e *LaggedError) Error() string {
	return fmt.Sprintf("PTY output receiver lagged by %d", e.Skipped)
}

// Output subscriptions start at the current tail, retain up to 1024 chunks,
// report loss explicitly, and stay open after reader EOF until Handle.Close.
type outputHub struct {
	mu             sync.Mutex
	values         [OutputCapacity][]byte
	tail, released uint64
	subs           map[*OutputSubscription]struct{}
	changed        chan struct{}
	closed         bool
}
type OutputSubscription struct {
	hub    *outputHub
	next   uint64
	closed bool
}

func newOutputHub() *outputHub {
	return &outputHub{subs: make(map[*OutputSubscription]struct{}), changed: make(chan struct{})}
}
func (h *outputHub) signal() { close(h.changed); h.changed = make(chan struct{}) }
func (h *outputHub) subscribe() *OutputSubscription {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := &OutputSubscription{hub: h, next: h.tail}
	h.subs[s] = struct{}{}
	return s
}
func (h *outputHub) publish(data []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.subs) == 0 {
		return
	}
	h.values[h.tail%OutputCapacity] = data
	h.tail++
	h.signal()
}
func (h *outputHub) release() {
	oldest := uint64(0)
	if h.tail > OutputCapacity {
		oldest = h.tail - OutputCapacity
	}
	h.released = max(h.released, oldest)
	minimum := h.tail
	for s := range h.subs {
		minimum = min(minimum, s.next)
	}
	for h.released < minimum {
		h.values[h.released%OutputCapacity] = nil
		h.released++
	}
}
func (h *outputHub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.closed = true
		h.signal()
	}
}
func (s *OutputSubscription) Close() {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if !s.closed {
		s.closed = true
		delete(h.subs, s)
		h.release()
		h.signal()
	}
}

var ErrOutputEmpty = errors.New("PTY output receiver empty")

func (s *OutputSubscription) tryLocked() ([]byte, error) {
	h := s.hub
	if s.closed {
		return nil, ErrOutputClosed
	}
	oldest := uint64(0)
	if h.tail > OutputCapacity {
		oldest = h.tail - OutputCapacity
	}
	if s.next < oldest {
		lost := oldest - s.next
		s.next = oldest
		h.release()
		return nil, &LaggedError{Skipped: lost}
	}
	if s.next < h.tail {
		data := append([]byte(nil), h.values[s.next%OutputCapacity]...)
		s.next++
		h.release()
		return data, nil
	}
	if h.closed {
		return nil, ErrOutputClosed
	}
	return nil, ErrOutputEmpty
}
func (s *OutputSubscription) TryRecv() ([]byte, error) {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	return s.tryLocked()
}

// Pending reports the captured receiver's backlog without consuming a frame or
// clearing a lag notification. Sender closure still permits retained output.
func (s *OutputSubscription) Pending() bool {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	return !s.closed && s.next < h.tail
}

// Ready exposes the existing wake-only metadata path; callers must still use
// TryRecv to distinguish data, lag and closure after waking.
func (s *OutputSubscription) Ready() <-chan struct{} { return s.notice() }

func (s *OutputSubscription) notice() <-chan struct{} {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.closed || h.closed || s.next < h.tail {
		return holderReady
	}
	return h.changed
}
func (s *OutputSubscription) Recv(ctx context.Context) ([]byte, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h := s.hub
		h.mu.Lock()
		data, err := s.tryLocked()
		changed := h.changed
		h.mu.Unlock()
		if err != ErrOutputEmpty {
			return data, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

// IsOutputClosed is useful when separating subscriber closure from reported loss.
func IsOutputClosed(err error) bool { return errors.Is(err, ErrOutputClosed) }
