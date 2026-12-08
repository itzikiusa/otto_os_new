package agentrun

import "otto/internal/sessionmanager"

// UsesManager observes the borrowed concrete manager; it does not start a turn.
func (s *Service) UsesManager(manager *sessionmanager.Manager) bool {
	return s != nil && manager != nil && s.manager == manager
}
