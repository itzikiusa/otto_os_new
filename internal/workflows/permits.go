package workflows

import (
	"context"
	"log/slog"

	"otto/internal/telemetry"
)

type permitWaiter struct {
	ctx   context.Context
	ready chan struct{}
}

// RuntimeCounts distinguishes parked drivers from active permits. Drivers are
// proportional to started runs (including parked approvals), not queued rows.
type RuntimeCounts struct{ Active, Parked, Queued, Drivers int }

func (s *Service) RuntimeCounts() RuntimeCounts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return RuntimeCounts{s.activeCount, len(s.parked), len(s.queue), len(s.active)}
}
func (s *Service) removeQueueLocked(id string) {
	next := s.queue[:0]
	for _, q := range s.queue {
		if q != id {
			next = append(next, q)
		}
	}
	s.queue = next
}
func (s *Service) releasePermit(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.permits[id] {
		return false
	}
	delete(s.permits, id)
	s.activeCount--
	s.parked[id] = true
	s.signal()
	return true
}
func (s *Service) reacquirePermit(ctx context.Context, id string, released bool) error {
	if !released {
		return nil
	}
	w := &permitWaiter{ctx: ctx, ready: make(chan struct{})}
	s.mu.Lock()
	if s.closed || ctx.Err() != nil {
		s.mu.Unlock()
		return ctx.Err()
	}
	s.waiters[id] = w
	s.queue = append(s.queue, id)
	s.signal()
	s.mu.Unlock()
	select {
	case <-w.ready:
		return ctx.Err()
	case <-ctx.Done():
		s.mu.Lock()
		if s.waiters[id] == w {
			delete(s.waiters, id)
			s.removeQueueLocked(id)
		}
		s.mu.Unlock()
		s.signal()
		return ctx.Err()
	}
}
func (s *Service) worker() {
	for {
		if s.ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		if len(s.queue) == 0 || s.activeCount >= s.o.MaxParallelRuns {
			s.mu.Unlock()
			select {
			case <-s.ctx.Done():
				return
			case <-s.wake:
				continue
			}
		}
		id := s.queue[0]
		s.queue = s.queue[1:]
		if w := s.waiters[id]; w != nil {
			delete(s.waiters, id)
			if w.ctx.Err() != nil {
				s.mu.Unlock()
				continue
			}
			s.activeCount++
			s.permits[id] = true
			delete(s.parked, id)
			close(w.ready)
			s.mu.Unlock()
			continue
		}
		observation := s.observations[id]
		delete(s.observations, id)
		if !s.owned[id] {
			s.mu.Unlock()
			continue
		}
		ctx, cancel := context.WithCancel(s.ctx)
		s.active[id] = cancel
		s.permits[id] = true
		s.activeCount++
		s.drivers.Go(func() { s.runRegisteredDriver(ctx, id, cancel, observation) })
		s.mu.Unlock()
	}
}

// runRegisteredDriver retains the original driver guard cleanup as one boundary.
func (s *Service) runRegisteredDriver(ctx context.Context, id string, cancel context.CancelFunc, observation *telemetry.DeferredSpan) {
	// Rust's spawned task panic drops DriverGuard without terminating ottod.
	// Retain that boundary: original cleanup runs before this outer recovery.
	defer func() {
		if recover() != nil {
			slog.ErrorContext(s.ctx, "workflow driver panicked; retained run for orphan recovery", "run", id)
		}
	}()
	defer cancel()
	defer func() {
		s.mu.Lock()
		if s.permits[id] {
			delete(s.permits, id)
			s.activeCount--
		}
		delete(s.active, id)
		delete(s.owned, id)
		delete(s.skips, id)
		delete(s.skipSteps, id)
		delete(s.parked, id)
		delete(s.waiters, id)
		s.removeQueueLocked(id)
		s.mu.Unlock()
		s.signal()
	}()
	s.run(ctx, id, observation)
}
