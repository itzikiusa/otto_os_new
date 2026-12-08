package apiclient

import "otto/internal/state"

// UsesStore identifies the actual selected repository owner without opening,
// querying or changing state. Child services borrow this repository and Store.
func (r *Repository) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && r.store == store
}
