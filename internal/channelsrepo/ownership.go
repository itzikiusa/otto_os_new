package channelsrepo

import "otto/internal/state"

// UsesStore reports immutable selected-state identity, not database liveness.
// Trusted hosts use this before borrowing channel metadata with shared secrets.
func (r *IntegrationsRepo) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && store.Reader != nil && store.Writer != nil && r.store == store
}
