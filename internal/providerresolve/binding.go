package providerresolve

import (
	"otto/internal/meta"
	"otto/internal/state"
)

// DependenciesMatch checks both captured repository owners and the live
// registry identity. It performs no provider resolution or settings reads.
func (r *Resolver) DependenciesMatch(s *state.Store, reg *meta.Registry) bool {
	return r != nil && s != nil && reg != nil && r.settings != nil && r.settings.UsesStore(s) && r.workspaces != nil && r.workspaces.UsesStore(s) && r.providers == reg
}
