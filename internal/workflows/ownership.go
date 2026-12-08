package workflows

import "otto/internal/state"

// UsesStore verifies trusted host borrowing by immutable selected-store identity.
// It performs no query and never activates a workflow or background driver.
func (s *Store) UsesStore(selected *state.Store) bool {
	return s != nil && s.db != nil && selected != nil && s.db == selected
}
