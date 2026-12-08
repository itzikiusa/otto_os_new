package bundledskillshttp

import (
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
)

type RequestGuard func(*http.Request, auth.Context, string) error
type Policy struct {
	store  *state.Store
	grants *access.GrantsRepo
	guard  RequestGuard
}

func NewPolicy(store *state.Store, guard RequestGuard) *Policy {
	if store == nil || store.Reader == nil || store.Writer == nil || guard == nil {
		return nil
	}
	return &Policy{store, access.NewGrantsRepo(store), guard}
}
func (p *Policy) UsesStore(store *state.Store) bool { return p != nil && p.store == store }
func (p *Policy) authorize(r *http.Request, a auth.Context, template string) error {
	if a.EffectiveUser.ID == "" {
		return core.Error{Kind: core.Unauthorized}
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	agent := a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPOnly || a.Scope != nil
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: agent, RootWithheld: agent && !read}))
	if a.MCPOnly {
		return core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
	}
	// Bundled installation is Skills:Edit (not the general Library Admin rung).
	// The source managed read-only check precedes share scope; require_root is a
	// handler gate after typed path/query extraction and feature admission.
	if e := p.guard(r, a, template); e != nil {
		return e
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		return core.Error{Kind: core.Forbidden, Detail: detail}
	}
	need := access.Edit
	if r.Method == "GET" {
		need = access.View
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Skills, need, "requires skills:"+need.String())
}
