package vault

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
	"strings"
)

type HTTPPolicy interface {
	Authorize(*http.Request, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
}
type HTTPRequestGuard func(*http.Request, auth.Context, string) error
type vaultHTTPPolicy struct {
	roles  *access.RoleChecker
	grants *access.GrantsRepo
	guard  HTTPRequestGuard
}

func NewHTTPPolicy(store *state.Store, guard HTTPRequestGuard) HTTPPolicy {
	if store == nil || guard == nil {
		return nil
	}
	return &vaultHTTPPolicy{access.NewRoleChecker(store), access.NewGrantsRepo(store), guard}
}
func (p *vaultHTTPPolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	if !strings.HasPrefix(pattern, "/api/v1/workspaces/{ws}/vault/vaults") {
		return core.Error{Kind: core.Forbidden, Detail: "route not permitted"}
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if err := p.guard(r, a, pattern); err != nil {
		return err
	}
	need := access.Edit
	if r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" || strings.HasSuffix(pattern, "/search") || strings.HasSuffix(pattern, "/okf/validate") {
		need = access.View
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Product, need, "requires product:"+need.String())
}
func (p *vaultHTTPPolicy) Workspace(ctx context.Context, a auth.Context, ws string, role auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, ws, role)
}
