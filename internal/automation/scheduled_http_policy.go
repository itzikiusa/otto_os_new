package automation

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
)

type ScheduledHTTPPolicy interface {
	Authorize(*http.Request, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
}
type ScheduledRequestGuard func(*http.Request, auth.Context, string) error
type scheduledHTTPPolicy struct {
	roles  *access.RoleChecker
	grants *access.GrantsRepo
	guard  ScheduledRequestGuard
}

func NewScheduledHTTPPolicy(store *state.Store, guard ScheduledRequestGuard) ScheduledHTTPPolicy {
	if store == nil || guard == nil {
		return nil
	}
	return &scheduledHTTPPolicy{access.NewRoleChecker(store), access.NewGrantsRepo(store), guard}
}
func (p *scheduledHTTPPolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if e := p.guard(r, a, pattern); e != nil {
		return e
	}
	if e := scheduledScopeError(a); e != nil {
		return e
	}
	need := access.Edit
	// The source feature policy uses GET alone, unlike its credential write
	// classification above. Presets, run history and report shapes are fixed View
	// even for HEAD; ordinary collection/task HEAD deliberately requires Edit.
	if r.Method == "GET" || pattern == "/api/v1/scheduled-tasks/presets" || pattern == "/api/v1/scheduled-tasks/{id}/runs" || pattern == "/api/v1/scheduled-tasks/runs/{run_id}/report" {
		need = access.View
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.ScheduledTasks, need, "requires scheduled_tasks:"+need.String())
}
func (p *scheduledHTTPPolicy) Workspace(ctx context.Context, a auth.Context, ws string, role auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, ws, role)
}
func scheduledScopeError(a auth.Context) error {
	if a.Scope == nil {
		return nil
	}
	s := "share token is scoped to a single session"
	if a.Scope.OTPPending {
		s = "share requires email-OTP verification"
	}
	return core.Error{Kind: core.Forbidden, Detail: s}
}
