package proof

import "otto/internal/events"

// UsesEvents checks the captured borrowed authority without querying state or
// claiming liveness. The selected repository must be initialized first.
func (s *Service) UsesEvents(bus *events.Bus) bool {
	return s != nil && s.repo != nil && s.repo.store != nil &&
		s.repo.store.Reader != nil && s.repo.store.Writer != nil &&
		bus != nil && s.events == bus
}
