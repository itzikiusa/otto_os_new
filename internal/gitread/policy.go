package gitread

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
	"strings"
)

type RequestGuard func(*http.Request, auth.Context, string) error
type Policy struct {
	roles  *access.RoleChecker
	grants *access.GrantsRepo
	guard  RequestGuard
}

func NewPolicy(store *state.Store, guard RequestGuard) *Policy {
	if store == nil || guard == nil {
		return nil
	}
	return &Policy{access.NewRoleChecker(store), access.NewGrantsRepo(store), guard}
}
func Authenticate(tokens *auth.Repo, r *http.Request) (auth.Context, error) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
		return auth.Context{}, core.Error{Kind: core.Unauthorized}
	}
	return tokens.Authenticate(r.Context(), header[7:])
}

// AcceptActor preserves the Git route's principal checks before any grant or saved-row lookup.
func AcceptActor(a auth.Context) error {
	switch {
	case a.EffectiveUser.ID == "":
		return core.Error{Kind: core.Unauthorized}
	case a.MCPOnly:
		return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	case a.Scope != nil:
		if a.Scope.OTPPending {
			return forbidden("share requires email-OTP verification")
		}
		return forbidden("share token is scoped to a single session")
	default:
		return nil
	}
}

func human(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func forbidden(detail string) error { return core.Error{Kind: core.Forbidden, Detail: detail} }
func (p *Policy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human(a), RootWithheld: !human(a) && !read}))
	if err := p.guard(r, a, pattern); err != nil {
		return err
	}
	need := access.View
	if !read {
		need = access.Edit
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Git, need, "requires git:"+need.String())
}
func (p *Policy) Workspace(ctx context.Context, a auth.Context, id string, min auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, id, min)
}
