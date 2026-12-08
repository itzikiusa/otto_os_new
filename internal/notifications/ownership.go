package notifications

import "otto/internal/state"

// UsesStore checks immutable selected-state identity without querying notices.
func (r *Repo) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && r.store == store && store.Reader != nil && store.Writer != nil
}
func (s *Service) UsesStore(store *state.Store) bool {
	return s != nil && s.events != nil && s.repo.UsesStore(store)
}
