package workspaces

import "otto/internal/state"

// UsesStore observes the existing captured state authority without querying it.
func (r *Repo) UsesStore(s *state.Store) bool {
	return r != nil && s != nil && s.Reader != nil && s.Writer != nil && r.store == s
}
