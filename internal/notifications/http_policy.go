package notifications

import (
	"net/http"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/valuejson"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
)

// HTTPPolicy covers the source central credential gates for these Exempt
// notification routes. It is required; absence is never an allow-all policy.
type HTTPPolicy interface {
	Authorize(*http.Request, auth.Context, string) error
}
type notificationHTTPPolicy struct{ sessions *sessionsrepo.Repo }

func NewHTTPPolicy(store *state.Store) HTTPPolicy {
	if store == nil || store.Reader == nil || store.Writer == nil {
		return nil
	}
	return &notificationHTTPPolicy{sessions: sessionsrepo.New(store)}
}
func httpRefusal(detail string) error { return core.Error{Kind: core.Forbidden, Detail: detail} }
func humanCredential(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func (p *notificationHTTPPolicy) Authorize(r *http.Request, a auth.Context, template string) error {
	if !notificationTemplate(template) {
		return httpRefusal("route not permitted")
	}
	if a.MCPOnly {
		return httpRefusal("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	human := humanCredential(a)
	// Source credential class is checked before read-only and share admission.
	if !read && template == "/api/v1/notifications/settings" && !human {
		return httpRefusal("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
	}
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if !read {
		sid := a.ManagedSessionID
		if sid == nil {
			sid = a.MCPSessionID
		}
		if sid != nil {
			row, e := p.sessions.Get(r.Context(), *sid)
			if e != nil {
				return httpRefusal("this agent session is read-only: it may read but not change anything")
			}
			meta, e := valuejson.Decode(row.Meta)
			if e != nil || agentpolicy.MetaIsReadOnly(meta) {
				return httpRefusal("this agent session is read-only: it may read but not change anything")
			}
		}
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return httpRefusal("share requires email-OTP verification")
		}
		return httpRefusal("share token is scoped to a single session")
	}
	// Every source notification route is policy::Exempt, including settings:
	// root authority is a separate handler check after its JSON extractor.
	return nil
}
