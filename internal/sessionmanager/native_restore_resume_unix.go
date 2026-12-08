//go:build darwin || linux

package sessionmanager

import (
	"context"

	"otto/internal/core"
	"otto/internal/sessionmodel"
)

// Explicit operator/lifecycle input, distinct from automatic EnsureLive. An
// archive retains historical native identity while the Session provider ID is
// inert/cleared. Only an actually acknowledged thread/resume restores it.
func (m *Manager) HumanResumeNativeThreadChecked(ctx context.Context, id, user string, scoped bool, expectedEpoch uint64, reauthorize func(context.Context) error) (sessionmodel.Session, error) {
	var zero sessionmodel.Session
	if ctx == nil || user == "" || reauthorize == nil {
		return zero, failure(core.Forbidden, "native resume requires checked caller authority")
	}
	if e := ctx.Err(); e != nil {
		return zero, e
	}
	if e := reauthorize(ctx); e != nil {
		return zero, e
	}
	m.spawnGate.RLock()
	defer m.spawnGate.RUnlock()
	if e := m.refuse(); e != nil {
		return zero, e
	}
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return zero, e
	}
	if e = s.lifecycle.lockContext(ctx); e != nil {
		return zero, e
	}
	defer s.lifecycle.Unlock()
	row, e := m.repo.Get(ctx, id)
	if e != nil {
		return zero, e
	}
	if !isNativeSession(row) || row.Kind != sessionmodel.Agent || row.Provider != "codex" || row.Archived {
		return zero, failure(core.Conflict, "session has no resumable native Codex identity")
	}
	state, e := m.repo.NativeState(ctx, id)
	if e != nil {
		return zero, e
	}
	if state.Epoch != expectedEpoch || state.ThreadID == "" {
		return zero, failure(core.Conflict, "native restored generation or thread identity changed")
	}
	if e = lockNativeControl(ctx, s); e != nil {
		return zero, e
	}
	m.mu.Lock()
	if m.sessions[id] != s || s.removed {
		m.mu.Unlock()
		s.control.Unlock()
		return zero, failure(core.Conflict, "native session slot changed")
	}
	alive := nativeAliveLocked(s)
	m.mu.Unlock()
	e = s.authority.human(user, scoped, false, expectedEpoch)
	s.control.Unlock()
	if e != nil {
		return zero, e
	}
	if alive {
		if row.ProviderSessionID != nil && *row.ProviderSessionID == state.ThreadID && (state.Phase == "idle" || state.Phase == "working" || state.Phase == "interrupting") {
			return m.repo.Get(ctx, id)
		}
		return zero, failure(core.Conflict, "native transport is already attaching; wait for its acknowledged thread")
	}
	if row.ProviderSessionID != nil && *row.ProviderSessionID != state.ThreadID {
		return zero, failure(core.Conflict, "native historical identity differs from current Session attribution")
	}
	// This transient launch copy selects only the trusted retained thread. The
	// actual Session provider ID stays cleared until the real response is bound.
	thread := state.ThreadID
	row.ProviderSessionID = &thread
	if e = m.resumeNativePreparedLocked(ctx, row, s, user, scoped, reauthorize); e != nil {
		return zero, e
	}
	return m.repo.Get(ctx, id)
}
