package activityrepo

import "otto/internal/state"

// UsesStore lets HTTP composition reject a foreign activity authority.
func (r *Repo) UsesStore(s *state.Store) bool {
	return r != nil && s != nil && r.store == s && s.Reader != nil && s.Writer != nil
}
