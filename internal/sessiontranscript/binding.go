package sessiontranscript

import (
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

// DependenciesMatch observes the actual session repository/manager binding.
// It performs no transcript lookup, root discovery or filesystem operation.
func (r *Resolver) DependenciesMatch(store *state.Store, manager *sessionmanager.Manager) bool {
	return r != nil && store != nil && manager != nil && r.o.Sessions != nil && r.o.Sessions.Pool() == store && r.o.Manager == manager
}
