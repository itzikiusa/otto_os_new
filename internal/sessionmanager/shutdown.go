package sessionmanager

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

const ShutdownLockWait = time.Second
const ShutdownLockBudget = 4 * time.Second

// A channel-backed mutex lets shutdown abandon its wait without leaving an
// acquisition goroutine behind. Other lifecycle users retain ordinary Lock/
// Unlock semantics; status observers can stop waiting when permanently retired.
type lifecycleMutex struct {
	once   sync.Once
	permit chan struct{}
}

func (l *lifecycleMutex) init() {
	l.once.Do(func() { l.permit = make(chan struct{}, 1); l.permit <- struct{}{} })
}
func (l *lifecycleMutex) Lock() { l.init(); <-l.permit }
func (l *lifecycleMutex) Unlock() {
	l.init()
	select {
	case l.permit <- struct{}{}:
	default:
		panic("sessionmanager: unlock unlocked lifecycle mutex")
	}
}
func (l *lifecycleMutex) TryLock() bool {
	l.init()
	select {
	case <-l.permit:
		return true
	default:
		return false
	}
}
func (l *lifecycleMutex) lockContext(ctx context.Context) error {
	l.init()
	if e := ctx.Err(); e != nil {
		return e
	}
	select {
	case <-l.permit:
		if e := ctx.Err(); e != nil {
			l.Unlock()
			return e
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (l *lifecycleMutex) lockFor(ctx context.Context, wait time.Duration) bool {
	if l.TryLock() {
		return true
	}
	if wait <= 0 {
		return false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-l.permit:
		return true
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}

func (m *Manager) closeObservers() {
	m.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(m.observers))
	for _, cancel := range m.observers {
		cancels = append(cancels, cancel)
	}
	for _, cancel := range m.nativeObservers {
		cancels = append(cancels, cancel)
	}
	m.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	m.observerTasks.Wait()
}

func (m *Manager) shutdown(ctx context.Context) (int, error) {
	m.spawnGate.Lock()
	m.spawnGate.Unlock()
	m.mu.Lock()
	ids := []string{}
	for id, s := range m.sessions {
		if s.handle != nil || s.native != nil {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	deadline := time.Now().Add(ShutdownLockBudget)
	retired := []*pty.Handle{}
	for i, id := range ids {
		if e := ctx.Err(); e != nil {
			return i, e
		}
		wait := max(time.Duration(0), min(time.Until(deadline), ShutdownLockWait))
		if handle := m.shutdownOne(ctx, id, m.inputSlot(id), wait); handle != nil {
			retired = append(retired, handle)
		}
	}
	return len(ids), m.joinHolderChildren(ctx, retired)
}
func (m *Manager) shutdownOne(ctx context.Context, id string, s *sessionState, wait time.Duration) *pty.Handle {
	if s.lifecycle.lockFor(ctx, wait) {
		defer s.lifecycle.Unlock()
	} else {
		slog.Warn("shutdown: resume lock busy — retiring the session without it", "session", id)
	}
	m.networksRuntime().Clear(id)
	m.mu.Lock()
	handle := s.handle
	native := m.detachNativeLocked(s)
	s.handle = nil
	s.passive = false
	m.publishGridLocked(s)
	m.mu.Unlock()
	closeNative(native)
	if handle != nil {
		_ = handle.Kill()
	}
	// Source shutdown is emergency process ownership, not ordinary KillSession:
	// neither a missing row nor a failed status write may prevent retirement.
	_ = m.repo.UpdateStatus(ctx, id, sessionmodel.Exited)
	if row, e := m.repo.Get(ctx, id); e == nil {
		m.retireCredentials(ctx, row)
		m.publish(events.SessionStatus{SessionID: id, WorkspaceID: row.WorkspaceID, Status: sessionmodel.Exited})
	}
	return handle
}
