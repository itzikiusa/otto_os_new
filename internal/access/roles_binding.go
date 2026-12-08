package access

import "otto/internal/state"

// UsesStore observes the actual role database; it does not grant any authority.
func (r *RoleChecker) UsesStore(s *state.Store) bool {
	return r != nil && s != nil && s.Reader != nil && s.Writer != nil && r.pool == s
}
