package canvas

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
)

// HTTPPolicy applies the host credential guard and real Canvas feature and
// workspace grants. HTTP deliberately keeps these separate: source global lists
// do not require a workspace role, while files may be visible through several.
type HTTPPolicy interface {
	Authorize(*http.Request, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
}
type HTTPRequestGuard func(*http.Request, auth.Context, string) error
type canvasHTTPPolicy struct {
	roles  *access.RoleChecker
	grants *access.GrantsRepo
	guard  HTTPRequestGuard
}

func NewHTTPPolicy(store *state.Store, guard HTTPRequestGuard) HTTPPolicy {
	if store == nil || guard == nil {
		return nil
	}
	return &canvasHTTPPolicy{access.NewRoleChecker(store), access.NewGrantsRepo(store), guard}
}
func (p *canvasHTTPPolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	switch pattern {
	case "/api/v1/canvas/scenes", "/api/v1/workspaces/{ws}/canvas/scenes", "/api/v1/canvas/scenes/{id}", "/api/v1/canvas/scenes/{id}/versions", "/api/v1/canvas/scenes/{id}/versions/{vid}/restore", "/api/v1/canvas/files/{sha}", "/api/v1/sessions/{sid}/canvas-refs", "/api/v1/sessions/{sid}/canvas-refs/{scene_id}":
	case "/api/v1/canvas/scenes/{id}/assist", "/api/v1/canvas/scenes/{id}/assist/stop", "/api/v1/canvas/assist/preview":
	default:
		return core.Error{Kind: core.Forbidden, Detail: "route not permitted"}
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if err := p.guard(r, a, pattern); err != nil {
		return err
	}
	if err := canvasScopeError(a); err != nil {
		return err
	}
	need := access.Edit
	if read {
		need = access.View
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Canvas, need, "requires canvas:"+need.String())
}

func canvasScopeError(a auth.Context) error {
	if a.Scope == nil {
		return nil
	}
	detail := "share token is scoped to a single session"
	if a.Scope.OTPPending {
		detail = "share requires email-OTP verification"
	}
	return core.Error{Kind: core.Forbidden, Detail: detail}
}
func (p *canvasHTTPPolicy) Workspace(ctx context.Context, a auth.Context, ws string, role auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, ws, role)
}
