package backuphttp

import (
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/valuejson"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"strings"
)

type Policy interface {
	Authorize(*http.Request, auth.Context, string) error
}
type policy struct {
	grants   *access.GrantsRepo
	sessions *sessionsrepo.Repo
}

func NewPolicy(store *state.Store) Policy {
	if store == nil || store.Reader == nil || store.Writer == nil {
		return nil
	}
	return &policy{access.NewGrantsRepo(store), sessionsrepo.New(store)}
}
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func human(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func (p *policy) Authorize(r *http.Request, a auth.Context, path string) error {
	if !HandlesHTTP(path) {
		return forbidden("route not permitted")
	}
	if a.MCPOnly {
		return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	person := human(a)
	secret := path == "/api/v1/state/archive" || path == "/api/v1/state/connections/export"
	admin := !read && (strings.HasPrefix(path, "/api/v1/state/git/") || path == "/api/v1/settings/import" || path == "/api/v1/state/restore" || path == "/api/v1/state/archive/restore")
	if !person && secret {
		return forbidden("an agent session's credential cannot reveal or mint credentials — a person signed in to Otto must do this")
	}
	if !person && admin {
		return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
	}
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !person, RootWithheld: !person && !read}))
	sid := a.ManagedSessionID
	if sid == nil {
		sid = a.MCPSessionID
	}
	if sid != nil && !agentpolicy.ReadOnlyRouteAllowed(r.Method, path) {
		row, e := p.sessions.Get(r.Context(), *sid)
		if e != nil {
			return forbidden("this agent session is read-only: it may read but not change anything")
		}
		meta, e := valuejson.Decode(row.Meta)
		if e != nil || agentpolicy.MetaIsReadOnly(meta) {
			return forbidden("this agent session is read-only: it may read but not change anything")
		}
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return forbidden("share requires email-OTP verification")
		}
		return forbidden("share token is scoped to a single session")
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Settings, access.Admin, "requires settings:admin")
}
