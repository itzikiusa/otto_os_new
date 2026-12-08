// Package backgroundstate owns the primary desktop's bounded presentation
// publisher. Native view identity and delivery admission remain in bridge/Host.
package backgroundstate

import (
	"context"
	"sync"

	"otto/internal/desktop/bridge"
)

// Source registers native notifications and takes the initial snapshot in one
// AppKit transaction. stop removes callback admission before it returns.
type Source interface {
	Watch(func(bridge.WindowBackgroundState)) (bridge.WindowBackgroundState, func(), error)
}

type publication struct {
	target bridge.EventTarget
	state  bridge.WindowBackgroundState
	epoch  uint64
	ctx    context.Context
}

type Service struct {
	lifecycle sync.Mutex // Bind/Close serialize native watch replacement/removal.
	mu        sync.Mutex
	source    Source
	deliver   func(context.Context, bridge.EventTarget, bridge.WindowBackgroundState) error
	wake      chan struct{}
	stopped   chan struct{}
	done      chan struct{}
	closed    bool
	ready     bool
	epoch     uint64
	target    bridge.EventTarget
	latest    bridge.WindowBackgroundState
	pending   *publication // Exactly one latest snapshot, never an event queue.
	cancel    context.CancelFunc
	bound     context.Context
	stopWatch func()
}

func New(source Source, deliver func(context.Context, bridge.EventTarget, bridge.WindowBackgroundState) error) *Service {
	s := &Service{source: source, deliver: deliver, wake: make(chan struct{}, 1), stopped: make(chan struct{}), done: make(chan struct{})}
	go s.run()
	return s
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) Bind(ctx context.Context, target bridge.EventTarget) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed || s.source == nil || s.deliver == nil || target.ViewID == 0 || target.Generation == 0 {
		s.mu.Unlock()
		return bridge.ErrUnavailable
	}
	stop, cancel := s.stopWatch, s.cancel
	s.stopWatch, s.cancel = nil, nil
	s.ready = false
	s.epoch++
	epoch := s.epoch
	s.target, s.latest, s.pending = target, bridge.WindowBackgroundState{}, nil
	bound, cancelBound := context.WithCancel(ctx)
	s.cancel = cancelBound
	s.bound = bound
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if stop != nil {
		stop()
	}
	accept := func(state bridge.WindowBackgroundState) {
		s.mu.Lock()
		if s.closed || s.epoch != epoch || bound.Err() != nil || state.Revision <= s.latest.Revision {
			s.mu.Unlock()
			return
		}
		s.latest = state
		s.pending = &publication{target: target, state: state, epoch: epoch, ctx: bound}
		ready := s.ready
		s.mu.Unlock()
		if ready {
			s.signal()
		}
	}
	initial, stopWatch, err := s.source.Watch(accept)
	if err != nil {
		cancelBound()
		if stopWatch != nil {
			stopWatch()
		}
		s.mu.Lock()
		s.pending = nil
		s.mu.Unlock()
		return err
	}
	accept(initial)
	s.mu.Lock()
	s.stopWatch = stopWatch
	s.ready = true
	s.mu.Unlock()
	s.signal()
	return nil
}

// Snapshot is for the host's authorized primary read-only builtin. The bridge
// must authorize Caller before entering this method; target is host-derived.
func (s *Service) Snapshot(target bridge.EventTarget) (bridge.WindowBackgroundState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.ready || s.target != target || s.latest.Revision == 0 || s.bound.Err() != nil {
		return bridge.WindowBackgroundState{}, bridge.ErrUnavailable
	}
	return s.latest, nil
}

// Revoke closes admission immediately on native navigation/pagehide. It never
// waits for AppKit or a queued delivery; Bind/Close remove the old watch and
// Close joins before Host releases the native view. Late old revokes cannot
// change a replacement generation's state.
func (s *Service) Revoke(target bridge.EventTarget) {
	s.mu.Lock()
	if s.target != target || s.closed {
		s.mu.Unlock()
		return
	}
	s.ready = false
	s.epoch++
	s.pending = nil
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Service) run() {
	defer close(s.done)
	for {
		select {
		case <-s.stopped:
			return
		case <-s.wake:
		}
		for {
			s.mu.Lock()
			pending := s.pending
			valid := !s.closed && s.ready && pending != nil && pending.epoch == s.epoch
			if valid || s.closed {
				s.pending = nil
			}
			s.mu.Unlock()
			if !valid {
				break
			}
			// The real EventRouter/Host revalidates the captured target both
			// here and on AppKit. Native callbacks never wait for this delivery.
			if pending.ctx.Err() == nil {
				_ = s.deliver(pending.ctx, pending.target, pending.state)
			}
		}
	}
}

// Close must be called off the AppKit main thread. A deadline never frees an
// in-flight owner; subsequent Close calls can still join the same done channel.
func (s *Service) Close(ctx context.Context) error {
	s.lifecycle.Lock()
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.ready = false
		s.pending = nil
		cancel, stop := s.cancel, s.stopWatch
		s.cancel, s.stopWatch = nil, nil
		close(s.stopped)
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if stop != nil {
			stop()
		}
	} else {
		s.mu.Unlock()
	}
	s.lifecycle.Unlock()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
