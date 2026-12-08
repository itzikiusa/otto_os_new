package notifications

import "otto/internal/events"

// UsesEvents checks the exact selected immutable bus/repository identity.
func (s *Service) UsesEvents(bus *events.Bus) bool {
	return s != nil && s.repo != nil && s.repo.store != nil && s.repo.store.Reader != nil && s.repo.store.Writer != nil && bus != nil && s.events == bus
}
