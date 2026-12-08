package libraryhttp

import (
	"net/http"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
)

type RequestGuard func(*http.Request, auth.Context, string) error
type sharedPolicy struct {
	grants *access.GrantsRepo
	guard  RequestGuard
}

func NewPolicy(s *state.Store, guard RequestGuard) Policy {
	if s == nil || guard == nil {
		return nil
	}
	return &sharedPolicy{access.NewGrantsRepo(s), guard}
}
func isRead(r *http.Request) bool {
	return r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
}
func human(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func forbidden(detail string) error { return core.Error{Kind: core.Forbidden, Detail: detail} }
func (p *sharedPolicy) Authorize(r *http.Request, a auth.Context, template string) error {
	if !knownTemplate(template) {
		return forbidden("route not permitted")
	}
	if err := p.guard(r, a, template); err != nil {
		return err
	}
	need := access.View
	// Source policy.rs uses GET alone for the feature ladder. HEAD still
	// retains its separate read-only credential classification above.
	if r.Method != http.MethodGet {
		need = access.Admin
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Skills, need, "requires skills:"+need.String())
}
func (h *handler) admit(w http.ResponseWriter, r *http.Request, template string) (auth.Context, bool) {
	a, err := h.o.Resolve(r)
	if err != nil {
		problem(w, r, err)
		return a, false
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return a, false
	}
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human(a), RootWithheld: !human(a) && !isRead(r)}))
	if a.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return a, false
	}
	if !isRead(r) && !human(a) {
		problem(w, r, forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"))
		return a, false
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(detail))
		return a, false
	}
	if err = h.o.Policy.Authorize(r, a, template); err != nil {
		problem(w, r, err)
		return a, false
	}
	return a, true
}
func requireRoot(r *http.Request, a auth.Context) error {
	if auth.RootAuthority(r.Context(), a.EffectiveUser) {
		return nil
	}
	if a.EffectiveUser.IsRoot {
		return auth.RootRefusal(r.Context())
	}
	return forbidden("library writes require root")
}
