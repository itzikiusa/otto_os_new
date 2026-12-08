package budget

import "otto/internal/state"

// UsesStore is an immutable composition check. It never reads usage or budget
// configuration and does not create a second state/credential authority.
func (s *Service) UsesStore(store *state.Store) bool {
	return s != nil && store != nil && s.store == store && s.settings != nil && s.workspaces != nil && s.totals != nil
}
