package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

var (
	ErrEmpty  = errors.New("room notice channel empty")
	ErrClosed = errors.New("room notice channel closed")
)

type LaggedError struct{ Skipped uint64 }

func (e *LaggedError) Error() string { return fmt.Sprintf("room receiver lagged by %d", e.Skipped) }

const noticeCapacity = 128

// One retained FIFO ring, independent cursors and a wakeup channel mirror the
// source bounded broadcast: publication never waits on receiver consumption.
type notices struct {
	mu             sync.Mutex
	items          [noticeCapacity]Notice
	tail, released uint64
	receivers      map[*Subscription]struct{}
	changed        chan struct{}
	closed         bool
}
type Subscription struct {
	ring   *notices
	next   uint64
	closed bool
}

func newNotices() *notices {
	return &notices{receivers: make(map[*Subscription]struct{}), changed: make(chan struct{})}
}
func (r *notices) signal() { close(r.changed); r.changed = make(chan struct{}) }
func (r *notices) subscribe() *Subscription {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &Subscription{ring: r, next: r.tail}
	r.receivers[s] = struct{}{}
	return s
}
func (r *notices) send(n Notice) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || len(r.receivers) == 0 {
		return
	}
	r.items[r.tail%noticeCapacity] = n.clone()
	r.tail++
	r.signal()
}
func (r *notices) clear() {
	oldest := uint64(0)
	if r.tail > noticeCapacity {
		oldest = r.tail - noticeCapacity
	}
	r.released = max(r.released, oldest)
	minimum := r.tail
	for s := range r.receivers {
		minimum = min(minimum, s.next)
	}
	for r.released < minimum {
		r.items[r.released%noticeCapacity] = Notice{}
		r.released++
	}
}
func (s *Subscription) Close() {
	r := s.ring
	r.mu.Lock()
	defer r.mu.Unlock()
	if !s.closed {
		s.closed = true
		delete(r.receivers, s)
		r.clear()
		r.signal()
	}
}
func (s *Subscription) try() (Notice, error) {
	r := s.ring
	if s.closed {
		return Notice{}, ErrClosed
	}
	oldest := uint64(0)
	if r.tail > noticeCapacity {
		oldest = r.tail - noticeCapacity
	}
	if s.next < oldest {
		skipped := oldest - s.next
		s.next = oldest
		r.clear()
		return Notice{}, &LaggedError{skipped}
	}
	if s.next < r.tail {
		n := r.items[s.next%noticeCapacity].clone()
		s.next++
		r.clear()
		return n, nil
	}
	if r.closed {
		return Notice{}, ErrClosed
	}
	return Notice{}, ErrEmpty
}
func (s *Subscription) TryRecv() (Notice, error) {
	r := s.ring
	r.mu.Lock()
	defer r.mu.Unlock()
	return s.try()
}
func (s *Subscription) Recv(ctx context.Context) (Notice, error) {
	for {
		r := s.ring
		r.mu.Lock()
		n, e := s.try()
		wake := r.changed
		r.mu.Unlock()
		if !errors.Is(e, ErrEmpty) {
			return n, e
		}
		select {
		case <-ctx.Done():
			return Notice{}, ctx.Err()
		case <-wake:
		}
	}
}

// Ready reports potential progress without consuming a notice. This permits a
// socket select loop to preserve the source ring's exact lag boundary instead
// of introducing a prefetch queue in front of it. Call TryRecv after wakeup.
func (s *Subscription) Ready() <-chan struct{} {
	r := s.ring
	r.mu.Lock()
	defer r.mu.Unlock()
	if s.closed || r.closed || s.next < r.tail {
		ready := make(chan struct{})
		close(ready)
		return ready
	}
	return r.changed
}
