package auth

import "otto/internal/state"

// UsesStore checks a host composition invariant without exposing or replacing
// the borrowed Store or authentication cache.
func (r *Repo) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && r.store == store
}
