package issues

import "otto/internal/state"

// UsesStore observes the exact selected authority; equal configuration or a nil
// pair is not a borrowed live repository binding.
func (r *Repository) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && r.pool == store
}
