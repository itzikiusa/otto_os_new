package sessionmanager

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

// SessionRetirement retains the original process capability, never a PID or a
// later slot lookup. It is private service plumbing, not an API authorization.
// The managed turn keeps its ordinary session lease until cleanup returns.
type SessionRetirement struct {
	once        sync.Once
	permit      chan struct{}
	original    *pty.Handle
	manager     *Manager
	slot        *sessionState
	generation  *sessionGeneration
	nativeEpoch uint64
	id          string
	kill        func() error
	wait        func(context.Context) error
	joined      atomic.Bool
}

// SameProcess compares retained capability identity, never observed process IDs.
func (r *SessionRetirement) SameProcess(other *SessionRetirement) bool {
	return other != nil && r.original != nil && r.original == other.original
}

func (r *SessionRetirement) Joined() bool { return r.joined.Load() }

func (r *SessionRetirement) Retire(ctx context.Context) error {
	if r == nil || r.kill == nil || r.wait == nil {
		return core.Error{Kind: core.Conflict, Detail: "original retirement capability is incomplete"}
	}
	r.once.Do(func() { r.permit = make(chan struct{}, 1); r.permit <- struct{}{} })
	select {
	case <-r.permit:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { r.permit <- struct{}{} }()
	if r.joined.Load() {
		return nil
	}
	if err := r.kill(); err != nil {
		return err
	}
	if err := r.wait(ctx); err != nil {
		return err
	}
	r.joined.Store(true)
	return nil
}

// SessionID identifies the original durable row; it is not process authority.
func (r *SessionRetirement) SessionID() string { return r.id }

// originalRetirement is called while the original slot lifecycle lock is held.
// This captures an actual handle argument, never a later lookup by SessionID.
func (m *Manager) originalRetirement(s *sessionState, id string, h *pty.Handle) *SessionRetirement {
	m.mu.Lock()
	generation, epoch := s.generation, s.nativeEpoch
	m.mu.Unlock()
	return &SessionRetirement{original: h, manager: m, slot: s, generation: generation, nativeEpoch: epoch, id: id, kill: h.Kill, wait: func(ctx context.Context) error {
		if _, err := h.Wait(ctx); err != nil {
			return err
		}
		if h.Holder() != nil {
			if !h.ReleaseHolderForShutdown() {
				return errors.New("original holder was detached before retirement")
			}
			owned, err := h.WaitHolderShutdown(ctx)
			if err != nil {
				return err
			}
			if !owned {
				return errors.New("PTY holder exited without an original child join capability")
			}
		}
		return nil
	}}
}

// CaptureSessionRetirement is retained for explicit callers. Managed owned
// startup uses CreateOwnedSession/EnsureLiveOwned to remove the return/capture gap.
func (m *Manager) CaptureSessionRetirement(ctx context.Context, id string) (*SessionRetirement, error) {
	s, err := m.checkedSlot(ctx, id)
	if err != nil {
		return nil, err
	}
	if err = s.lifecycle.lockContext(ctx); err != nil {
		return nil, err
	}
	defer s.lifecycle.Unlock()
	m.mu.Lock()
	h, native, generation := s.handle, s.native, s.generation
	m.mu.Unlock()
	if h == nil || native != nil || generation == nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "original PTY retirement capability unavailable"}
	}
	return m.originalRetirement(s, id, h), nil
}

// OwnedRetirementLease holds only the original slot lifecycle lock. The DB
// owner may remove its private directory before Release; no arbitrary public
// callback is invoked under the manager lock.
type OwnedRetirementLease struct {
	manager    *Manager
	capability *SessionRetirement
	mu         sync.Mutex
	held       bool
}

func (l *OwnedRetirementLease) Release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held {
		l.held = false
		l.capability.slot.lifecycle.Unlock()
	}
}
func (m *Manager) AcquireOwnedRetirement(ctx context.Context, r *SessionRetirement) (*OwnedRetirementLease, error) {
	if r == nil || r.manager != m || r.slot == nil || r.generation == nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "original session generation capability unavailable"}
	}
	s := r.slot
	if err := s.lifecycle.lockContext(ctx); err != nil {
		return nil, err
	}
	m.mu.Lock()
	same := m.sessions[r.id] == s && !s.removed && s.generation == r.generation && s.nativeEpoch == r.nativeEpoch && s.native == nil && (s.handle == r.original || s.handle == nil)
	m.mu.Unlock()
	if !same {
		s.lifecycle.Unlock()
		// Only the retained OLD handle is retired; the replacement is never adopted.
		return nil, errors.Join(core.Error{Kind: core.Conflict, Detail: "original session generation was replaced"}, r.Retire(ctx))
	}
	return &OwnedRetirementLease{manager: m, capability: r, held: true}, nil
}
func (m *Manager) RetireOwnedSession(ctx context.Context, r *SessionRetirement, suspend bool) error {
	lease, err := m.AcquireOwnedRetirement(ctx, r)
	if err != nil {
		return err
	}
	defer lease.Release()
	return lease.Retire(ctx, suspend)
}

// Retire may kill/join only the captured process and edits only that generation.
func (l *OwnedRetirementLease) Retire(ctx context.Context, suspend bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.held {
		return core.Error{Kind: core.Conflict, Detail: "original retirement lease was released"}
	}
	m, r := l.manager, l.capability
	s := r.slot
	if err := r.Retire(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	if s.handle == r.original {
		s.handle = nil
		s.passive = false
		m.publishGridLocked(s)
	}
	m.mu.Unlock()
	m.networksRuntime().Clear(r.id)
	row, err := m.repo.Get(ctx, r.id)
	if err != nil {
		return err
	}
	m.retireCredentials(ctx, row)
	status := sessionmodel.Exited
	message := "Killed"
	if suspend {
		status = sessionmodel.Reconnectable
		message = "Suspended (freed memory, still resumable)"
	}
	if err = m.repo.UpdateStatus(ctx, r.id, status); err != nil {
		return err
	}
	m.publish(events.SessionStatus{SessionID: r.id, WorkspaceID: row.WorkspaceID, Status: status})
	m.recordLifecycle(row, message)
	if suspend {
		m.stampSuspended(ctx, row, "released", nil)
	}
	return nil
}
