package workgraph

import (
	"otto/internal/events"
	"otto/internal/state"
)

// DependenciesMatch checks immutable trusted host authority without querying or
// activating the selected database/event bus.
func (s *Service) DependenciesMatch(store *state.Store, bus *events.Bus) bool {
	return s != nil && s.repo != nil && store != nil && store.Reader != nil && store.Writer != nil && s.repo.store == store && s.repo.reader != nil && bus != nil && s.events == bus
}
