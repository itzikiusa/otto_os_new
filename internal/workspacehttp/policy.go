package workspacehttp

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

// NewPolicy uses actual role/grant repositories. The additional request guard
// is mandatory: it resolves managed-session read-only state and any host-wide
// admission constraints. There is deliberately no permissive nil fallback.
func NewPolicy(store *state.Store, guard RequestGuard) Policy {
	if store == nil || guard == nil {
		return nil
	}
	return &sharedPolicy{access.NewRoleChecker(store), access.NewGrantsRepo(store), guard}
}
func human(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func forbidden(detail string) error { return core.Error{Kind: core.Forbidden, Detail: detail} }
func (p *sharedPolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	read := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human(a), RootWithheld: !human(a) && !read}))
	// These are the source credential-class Admin writes. Ordinary workspace
	// creation/config edits are intentionally not promoted to human-only routes.
	if !read && !human(a) && (pattern == "/api/v1/workspaces/{id}/members" || pattern == "/api/v1/library/default-soul") {
		return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
	}
	if e := p.guard(r, a, pattern); e != nil {
		return e
	}
	var feature access.Feature
	need := access.View
	switch pattern {
	case "/api/v1/workspaces", "/api/v1/workspaces/{id}", "/api/v1/workspaces/{id}/members":
		return nil
	case "/api/v1/workspaces/scratch":
		feature = access.Agents
	case "/api/v1/workspaces/{id}/context":
		feature = access.Context
		if r.Method == http.MethodPut {
			need = access.Admin
		}
	case "/api/v1/workspaces/{id}/context/materialize":
		feature = access.Context
		need = access.Edit
	case "/api/v1/workspaces/{id}/context/preview":
		feature = access.Context
	case "/api/v1/library/default-soul":
		feature = access.Skills
		if !read {
			need = access.Admin
		}
	default:
		return forbidden("route not permitted")
	}
	// Source feature and workspace-role gates retain IsRoot even on ordinary
	// agent writes. RootAuthority withholding applies to root-only helpers.
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, feature, need, "requires "+feature.String()+":"+need.String())
}
func (p *sharedPolicy) Workspace(ctx context.Context, a auth.Context, id string, min auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, id, min)
}
