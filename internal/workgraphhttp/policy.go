package workgraphhttp

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
)

type RequestGuard func(*http.Request, auth.Context, string) error
type sharedPolicy struct {
	roles  *access.RoleChecker
	grants *access.GrantsRepo
	guard  RequestGuard
}

func NewPolicy(store *state.Store, guard RequestGuard) Policy {
	if store == nil || guard == nil {
		return nil
	}
	return &sharedPolicy{access.NewRoleChecker(store), access.NewGrantsRepo(store), guard}
}
func (p *sharedPolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	if !knownTemplate(pattern) {
		return core.Error{Kind: core.Forbidden, Detail: "route not permitted"}
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if !read && !human && pattern == "/api/v1/workspaces/{wid}/workgraph/approvals/{aid}/decide" {
		return core.Error{Kind: core.Forbidden, Detail: "an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"}
	}
	if e := p.guard(r, a, pattern); e != nil {
		return e
	}
	if e := scopeError(a); e != nil {
		return e
	}
	need := access.Edit
	// Source policy.rs1091 uses GET alone for the feature rung. HEAD remains
	// a credential read above but requires Mission Control Edit.
	if r.Method == "GET" {
		need = access.View
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.MissionControl, need, "requires mission_control:"+need.String())
}
func (p *sharedPolicy) Workspace(ctx context.Context, a auth.Context, workspace string, role auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, workspace, role)
}

func scopeError(a auth.Context) error {
	if a.Scope == nil {
		return nil
	}
	detail := "share token is scoped to a single session"
	if a.Scope.OTPPending {
		detail = "share requires email-OTP verification"
	}
	return core.Error{Kind: core.Forbidden, Detail: detail}
}
