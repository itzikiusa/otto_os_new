package gitservice

import "otto/internal/state"

// UsesStore is an immutable composition check against the exact captured pool.
// It performs no SQL, authorization or discovery, and survives facade copies.
func (s *Store) UsesStore(store *state.Store) bool {
	return s != nil && store != nil && s.state == store
}
