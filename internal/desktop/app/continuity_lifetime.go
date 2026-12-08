package app

import (
	"errors"
	"sync"
	"sync/atomic"
)

type continuityImportOwner interface{ revokeContinuity() }

// Startup publication and cancellation/close are one ownership protocol. The
// mutex never crosses native queue dispatch or profile cleanup.
type continuityOwnerSlot struct {
	mu      sync.Mutex
	closing bool
	owner   continuityImportOwner
}

func (s *continuityOwnerSlot) publish(owner continuityImportOwner) bool {
	if owner == nil {
		return false
	}
	s.mu.Lock()
	if s.closing || s.owner != nil {
		s.mu.Unlock()
		owner.revokeContinuity()
		return false
	}
	s.owner = owner
	s.mu.Unlock()
	return true
}
func (s *continuityOwnerSlot) close() {
	s.mu.Lock()
	s.closing = true
	owner := s.owner
	s.mu.Unlock()
	if owner != nil {
		owner.revokeContinuity()
	}
}

// A lock may outlive a failed shutdown, but cannot be released by an error path
// while native writers have not positively retired. Strong retention prevents
// os.File finalizers from silently releasing the selected-profile fence.
type continuityProfileLease struct {
	started      atomic.Bool
	retired      atomic.Bool
	unproved     atomic.Bool
	closeProfile func() error
	closeOnce    sync.Once
	closeErr     error
	onClosed     func()
}

var retainedContinuityLeases sync.Map

func (l *continuityProfileLease) release() error {
	if l.unproved.Load() || l.started.Load() && !l.retired.Load() {
		retainedContinuityLeases.Store(l, l)
		return errors.New("selected profile fence retained: borrower retirement is unproved")
	}
	l.closeOnce.Do(func() {
		l.closeErr = l.closeProfile()
		if l.closeErr == nil {
			retainedContinuityLeases.Delete(l)
			if l.onClosed != nil {
				l.onClosed()
			}
		} else {
			retainedContinuityLeases.Store(l, l)
		}
	})
	return l.closeErr
}
