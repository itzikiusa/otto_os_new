package connectionsessions

import (
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

// UsesHost checks only captured shared dependency identity; it starts no work.
func (r *Runtime) UsesHost(store *state.Store, manager *sessionmanager.Manager) bool {
	return r != nil && store != nil && manager != nil && r.manager == manager && r.workspaces.UsesStore(store)
}
