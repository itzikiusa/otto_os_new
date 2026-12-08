// Package usagehttp exposes the source usage routes; construction does not start
// the engine, tailer, sampler, installer, or any background task.
package usagehttp

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmodel"
	"otto/internal/state"
)

type RequestGuard func(*http.Request, auth.Context, string) error
type Policy interface {
	Authorize(*http.Request, auth.Context, string, bool) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
	Session(context.Context, auth.Context, sessionmodel.Session) error
}
type sharedPolicy struct {
	roles     *access.RoleChecker
	grants    *access.GrantsRepo
	resources *resourceaccess.Checker
	guard     RequestGuard
}

func NewPolicy(store *state.Store, guard RequestGuard) Policy {
	if store == nil || guard == nil {
		return nil
	}
	return &sharedPolicy{access.NewRoleChecker(store), access.NewGrantsRepo(store), resourceaccess.New(store), guard}
}
func (p *sharedPolicy) Authorize(r *http.Request, a auth.Context, pattern string, admin bool) error {
	agent := a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPOnly || a.Scope != nil
	write := r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: agent, RootWithheld: agent && write}))
	if e := p.guard(r, a, pattern); e != nil {
		return e
	}
	need := access.View
	if admin {
		need = access.Admin
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Usage, need, "requires usage:"+need.String())
}
func (p *sharedPolicy) Workspace(ctx context.Context, a auth.Context, id string, role auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, id, role)
}
func (p *sharedPolicy) Session(ctx context.Context, a auth.Context, s sessionmodel.Session) error {
	if e := p.resources.Check(ctx, a.EffectiveUser, s); e != nil {
		return e
	}
	if !access.SessionOwnerOrAdmin(ctx, p.roles, a.EffectiveUser, s.WorkspaceID, s.CreatedBy) {
		return core.Error{Kind: core.Forbidden, Detail: "not the session owner or a workspace admin"}
	}
	return nil
}
