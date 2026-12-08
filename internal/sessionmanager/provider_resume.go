package sessionmanager

import "otto/internal/pty"

// ProviderSupportsResume retains source manager.providers().supports_resume for
// cleanup consumers without creating a second registry or guessing by name.
func (m *Manager) ProviderSupportsResume(provider string) bool {
	return m.providers.SupportsResume(provider)
}

// ProviderCapturesSessionID retains the actual shared provider capability for
// callers that must allow EnsureLive's bounded late-ID recovery before routing.
func (m *Manager) ProviderCapturesSessionID(provider string) bool {
	return m.providers.CapturesSessionID(provider)
}

// RecoveryProcessState is an observation of the original manager authorities,
// never a PID/token that lets callers adopt or signal an unrelated process.
type RecoveryProcessState struct{ HandlePresent, PositivelyExited, Deferred bool }

// RecoveryProcessState snapshots handle and deferred-holder membership under
// the same manager lock, so recovery cannot combine different map generations.
func (m *Manager) RecoveryProcessState(id string) RecoveryProcessState {
	m.mu.Lock()
	var handle *pty.Handle
	if slot := m.sessions[id]; slot != nil {
		handle = slot.handle
	}
	deferred := m.deferred[id] != ""
	m.mu.Unlock()
	return RecoveryProcessState{HandlePresent: handle != nil, PositivelyExited: handle != nil && handle.HasExited(), Deferred: deferred}
}
