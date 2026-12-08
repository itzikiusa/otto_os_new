package agentpolicy

import (
	"otto/internal/events"
	"otto/internal/state"
)

// DependenciesMatch observes the immutable host binding; it neither queries
// policy nor substitutes authority. The selected owners still control lifetime.
func (s *Service) DependenciesMatch(store *state.Store, bus *events.Bus, bootID string) bool {
	return s != nil && store != nil && bus != nil && bootID != "" && s.options.Store == store && s.options.Events == bus && s.options.BootID == bootID
}
