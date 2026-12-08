package sessiontranscripthttp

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
	Authorize(*http.Request, auth.Context, string) error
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
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func human(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func (p *sharedPolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human(a), RootWithheld: !human(a) && !read}))
	if err := p.guard(r, a, pattern); err != nil {
		return err
	}
	if !knownPattern(pattern) {
		return forbidden("route not permitted")
	}
	need := access.Edit
	if r.Method == "GET" || pattern == "/api/v1/sessions/{id}/transcript/touch" || pattern == "/api/v1/workspaces/{wid}/transcript/touch" {
		need = access.View
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
}
func (p *sharedPolicy) Workspace(ctx context.Context, a auth.Context, id string, role auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, id, role)
}
func (p *sharedPolicy) Session(ctx context.Context, a auth.Context, s sessionmodel.Session) error {
	if err := p.resources.Check(ctx, a.EffectiveUser, s); err != nil {
		return err
	}
	if !access.SessionOwnerOrAdmin(ctx, p.roles, a.EffectiveUser, s.WorkspaceID, s.CreatedBy) {
		return forbidden("not the session owner or a workspace admin")
	}
	return nil
}

func knownPattern(p string) bool {
	switch p {
	case "/api/v1/sessions/{id}/tasks", "/api/v1/workspaces/{wid}/history/import", "/api/v1/workspaces/{wid}/history/rescan", "/api/v1/sessions/{id}/inbox", "/api/v1/workspaces/{wid}/history", "/api/v1/workspaces/{wid}/history/page", "/api/v1/workspaces/{wid}/history/transcript", "/api/v1/workspaces/{wid}/history/artifacts", "/api/v1/workspaces/{wid}/history/transcript/images/{img_id}", "/api/v1/sessions/{id}/artifacts/{artifact_id}", "/api/v1/sessions/{id}/transcript", "/api/v1/sessions/{id}/transcript/touch", "/api/v1/workspaces/{wid}/transcript/touch", "/api/v1/sessions/{id}/transcript/images/{img_id}", "/api/v1/sessions/{id}/transcript/tool/{tool_id}", "/api/v1/sessions/{id}/artifacts":
		return true
	}
	return false
}
