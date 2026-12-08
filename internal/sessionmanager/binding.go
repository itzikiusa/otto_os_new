package sessionmanager

import (
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/state"
)

// DependenciesMatch observes the existing repository and bus identity without
// admitting work or changing any manager/session lifecycle.
func (m *Manager) DependenciesMatch(store *state.Store, bus *events.Bus) bool {
	return m != nil && store != nil && bus != nil && m.repo != nil && m.repo.Pool() == store && m.events == bus
}

// UsesProviders observes the source host's shared live registry identity. It
// does not resolve executable paths or read user/provider configuration.
func (m *Manager) UsesProviders(registry *meta.Registry) bool {
	return m != nil && registry != nil && m.providers == registry
}
