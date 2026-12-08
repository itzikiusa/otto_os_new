package automation

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
)

type GoalHTTPPolicy = ScheduledHTTPPolicy

type goalHTTPPolicy struct {
	roles *access.RoleChecker
	guard ScheduledRequestGuard
}

func NewGoalHTTPPolicy(store *state.Store, guard ScheduledRequestGuard) GoalHTTPPolicy {
	if store == nil || guard == nil {
		return nil
	}
	return &goalHTTPPolicy{access.NewRoleChecker(store), guard}
}
func (p *goalHTTPPolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if e := p.guard(r, a, pattern); e != nil {
		return e
	}
	// Source policy.rs899–908 explicitly exempts Goal Loops from feature grants.
	return scheduledScopeError(a)
}
func (p *goalHTTPPolicy) Workspace(ctx context.Context, a auth.Context, ws string, role auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, ws, role)
}
