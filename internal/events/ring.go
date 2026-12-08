package events

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

var (
	ErrClosed        = errors.New("event channel closed")
	ErrEmpty         = errors.New("event channel empty")
	ErrNoSubscribers = errors.New("event channel has no subscribers")
	ErrNotStreaming  = errors.New("event is not a streaming variant")
	ErrInvalidEvent  = errors.New("event is nil")
)

type LaggedError struct{ Skipped uint64 }

func (e *LaggedError) Error() string { return fmt.Sprintf("event receiver lagged by %d", e.Skipped) }

// ring follows tokio broadcast semantics: one bounded retained sequence shared
// by receivers, no producer blocking, loss reported before the oldest retained
// item, and values released as soon as every current receiver advances past them.
type ring[T any] struct {
	mu             sync.Mutex
	values         []T
	tail, released uint64
	receivers      map[*receiver[T]]struct{}
	changed        chan struct{}
	closed         bool
}
type receiver[T any] struct {
	ring   *ring[T]
	next   uint64
	closed bool
}

func newRing[T any](capacity int) (*ring[T], error) {
	if capacity <= 0 {
		return nil, errors.New("event capacity must be positive")
	}
	size := 1
	for size < capacity {
		if size > int(^uint(0)>>1)/2 {
			return nil, errors.New("event capacity overflows")
		}
		size *= 2
	}
	return &ring[T]{values: make([]T, size), receivers: make(map[*receiver[T]]struct{}), changed: make(chan struct{})}, nil
}
func (r *ring[T]) signalLocked() { close(r.changed); r.changed = make(chan struct{}) }
func (r *ring[T]) subscribe() *receiver[T] {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &receiver[T]{ring: r, next: r.tail}
	r.receivers[s] = struct{}{}
	return s
}
func (r *ring[T]) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.receivers) }
func (r *ring[T]) send(value T) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, ErrClosed
	}
	if len(r.receivers) == 0 {
		return 0, ErrNoSubscribers
	}
	r.values[r.tail%uint64(len(r.values))] = value
	r.tail++
	r.signalLocked()
	return len(r.receivers), nil
}
func (r *ring[T]) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		r.closed = true
		r.signalLocked()
	}
}
func (r *ring[T]) clearConsumedLocked() {
	oldest := uint64(0)
	if r.tail > uint64(len(r.values)) {
		oldest = r.tail - uint64(len(r.values))
	}
	if r.released < oldest {
		r.released = oldest
	}
	minimum := r.tail
	for receiver := range r.receivers {
		if receiver.next < minimum {
			minimum = receiver.next
		}
	}
	var zero T
	for r.released < minimum {
		r.values[r.released%uint64(len(r.values))] = zero
		r.released++
	}
}
func (s *receiver[T]) close() {
	r := s.ring
	r.mu.Lock()
	defer r.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	delete(r.receivers, s)
	r.clearConsumedLocked()
	r.signalLocked()
}
func (s *receiver[T]) tryLocked() (T, error) {
	var zero T
	r := s.ring
	if s.closed {
		return zero, ErrClosed
	}
	oldest := uint64(0)
	if r.tail > uint64(len(r.values)) {
		oldest = r.tail - uint64(len(r.values))
	}
	if s.next < oldest {
		skipped := oldest - s.next
		s.next = oldest
		r.clearConsumedLocked()
		return zero, &LaggedError{Skipped: skipped}
	}
	if s.next < r.tail {
		value := r.values[s.next%uint64(len(r.values))]
		s.next++
		r.clearConsumedLocked()
		return value, nil
	}
	if r.closed {
		return zero, ErrClosed
	}
	return zero, ErrEmpty
}
func (s *receiver[T]) tryRecv() (T, error) {
	r := s.ring
	r.mu.Lock()
	defer r.mu.Unlock()
	return s.tryLocked()
}
func (s *receiver[T]) recv(ctx context.Context) (T, error) {
	for {
		var zero T
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		r := s.ring
		r.mu.Lock()
		value, err := s.tryLocked()
		changed := r.changed
		r.mu.Unlock()
		if !errors.Is(err, ErrEmpty) {
			return value, err
		}
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-changed:
		}
	}
}
