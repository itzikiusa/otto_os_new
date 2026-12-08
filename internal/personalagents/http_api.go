package personalagents

import (
	"context"
	"otto/internal/agentpolicy"
	"otto/internal/events"
	"otto/internal/personalagentsrepo"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

// EnsureWorkspace is the same concrete source provisioning path used by a run;
// the chat-session HTTP host must not reconstruct a second workspace builder.
func (e *Engine) EnsureWorkspace(ctx context.Context, agent personalagentsrepo.PersonalAgent) (string, error) {
	return e.ensureWorkspace(ctx, agent)
}

// DependenciesMatch lets the HTTP composition reject accidentally mixed host
// authorities. It compares borrowed objects without adding a policy decision.
func (e *Engine) DependenciesMatch(store *state.Store, manager *sessionmanager.Manager, policy *agentpolicy.Service, bus *events.Bus) bool {
	return e != nil && store != nil && manager != nil && policy != nil && bus != nil && e.o.Store == store && e.o.Manager == manager && e.o.Policy == policy && e.o.Events == bus
}
