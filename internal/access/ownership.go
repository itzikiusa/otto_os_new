package access

import "otto/internal/state"

// UsesStore preserves by-value cache/invalidator wrappers while allowing the
// host to reject a foreign grants authority before feature activation.
func (r *GrantsRepo) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && r.pool == store
}
