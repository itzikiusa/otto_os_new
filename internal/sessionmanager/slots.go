package sessionmanager

import "context"

func newSessionState(id string) *sessionState {
	return &sessionState{id: id, conns: make(map[uint64]struct{}), grids: make(map[*GridSubscription]struct{}), evictions: make(map[*EvictionSubscription]struct{})}
}

// slot admits an explicit owner (a viewer/turn/holder capability). Callers that
// may launch or mutate a durable row use checkedSlot; callbacks use inputSlot.
func (m *Manager) slot(id string) *sessionState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.slotLocked(id)
}
func (m *Manager) slotLocked(id string) *sessionState {
	if s := m.sessions[id]; s != nil {
		return s
	}
	s := newSessionState(id)
	m.sessions[id] = s
	return s
}

// Holder adoption has an explicit process capability before handle publication.
// Keep its admission pinned while any transient viewer closes concurrently.
func (m *Manager) holdSlot(id string) *sessionState {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.slotLocked(id)
	s.slotOwners++
	return s
}
func (m *Manager) releaseSlot(s *sessionState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.slotOwners--
	m.pruneTransientSlotLocked(s)
}

// inputSlot never roots a missing ID. Existing callbacks may retain the old
// pointer after removal, but cannot manufacture a replacement registry owner.
func (m *Manager) inputSlot(id string) *sessionState {
	m.mu.Lock()
	s := m.sessions[id]
	m.mu.Unlock()
	if s == nil {
		return newSessionState(id)
	}
	return s
}

// checkedSlot propagates repository errors. Only a cold miss/transient viewer
// needs a row read; a removal epoch fences that read without holding mu over IO.
func (m *Manager) checkedSlot(ctx context.Context, id string) (*sessionState, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m.mu.Lock()
		s, epoch := m.sessions[id], m.slotEpoch
		if s != nil && s.durable {
			m.mu.Unlock()
			return s, nil
		}
		m.mu.Unlock()
		if _, err := m.repo.Get(ctx, id); err != nil {
			return nil, err
		}
		m.mu.Lock()
		if epoch != m.slotEpoch {
			m.mu.Unlock()
			continue
		}
		s = m.sessions[id]
		if s == nil {
			s = newSessionState(id)
			m.sessions[id] = s
		}
		s.durable = true
		m.mu.Unlock()
		return s, nil
	}
}

// Caller holds mu. Transient view-only IDs live exactly as long as their
// external owners; durable sessions remain resident until explicit removal.
func (m *Manager) pruneTransientSlotLocked(s *sessionState) {
	if s.durable || s.removed || s.slotOwners > 0 || s.handle != nil || s.native != nil || s.capture != nil || len(s.conns) > 0 || len(s.grids) > 0 || len(s.evictions) > 0 || s.turns > 0 {
		return
	}
	if m.sessions[s.id] == s {
		delete(m.sessions, s.id)
		m.slotEpoch++
	}
}
