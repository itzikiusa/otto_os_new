package runwithotto

import "otto/internal/state"

// UsesStore identifies the actual borrowed state owner for trusted host
// composition. It grants no HTTP/workspace authority and mutates no lifecycle.
func (r *Runtime) UsesStore(store *state.Store) bool {
	return store != nil && r != nil && r.o.Service != nil && r.o.Service.UsesStore(store)
}
func (s *Service) UsesStore(store *state.Store) bool {
	return store != nil && s != nil && s.o.Store == store
}
