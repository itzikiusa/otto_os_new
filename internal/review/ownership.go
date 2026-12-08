package review

import (
	"otto/internal/events"
	"otto/internal/state"
)

// UsesStore reports captured dependency identity, not database liveness. It is
// used by trusted hosts to compose one actual authority without another DAO.
func (r *Repository) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && store.Reader != nil && store.Writer != nil && r.store == store
}
func (r *Runtime) Repository() *Repository {
	if r == nil {
		return nil
	}
	return r.o.Reviews
}
func (r *Runtime) UsesStore(store *state.Store) bool {
	return r != nil && r.o.Reviews.UsesStore(store)
}
func (r *Runtime) UsesEvents(bus *events.Bus) bool {
	return r != nil && bus != nil && r.o.Events == bus
}
