package workflowhttp

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"strings"
)

type Policy interface {
	Authorize(*http.Request, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
}
type policy struct {
	db       *state.Store
	roles    *access.RoleChecker
	grants   *access.GrantsRepo
	sessions *sessionsrepo.Repo
}

func NewPolicy(db *state.Store) Policy {
	if db == nil {
		return nil
	}
	return &policy{db, access.NewRoleChecker(db), access.NewGrantsRepo(db), sessionsrepo.New(db)}
}
func Human(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }

const graphWriteRefused = "an agent session's credential cannot change a workflow's graph — a person signed in to Otto must edit it"
const approvalSkipRefused = "this would skip a human approval step — an agent session's credential cannot start or retry a run below an approval gate; a person must do it"
const humanRefused = "an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"

func (p *policy) Authorize(r *http.Request, a auth.Context, template string) error {
	if a.MCPOnly {
		return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	// Source Admin credential classification runs before read-only/scope gates.
	if r.Method == "POST" && strings.HasSuffix(template, "/approve") && !Human(a) {
		return forbidden(humanRefused)
	}
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !Human(a), RootWithheld: !Human(a) && r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"}))
	if !agentpolicy.ReadOnlyRouteAllowed(r.Method, template) {
		id := a.ManagedSessionID
		if id == nil {
			id = a.MCPSessionID
		}
		if id != nil {
			row, e := p.sessions.Get(r.Context(), *id)
			if e != nil {
				return forbidden("this agent session is read-only: it may read but not change anything")
			}
			var meta any
			if e = decodeValue(row.Meta, &meta); e != nil || agentpolicy.MetaIsReadOnly(meta) {
				return forbidden("this agent session is read-only: it may read but not change anything")
			}
		}
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return forbidden("share requires email-OTP verification")
		}
		return forbidden("share token is scoped to a single session")
	}
	if template == "/api/v1/workflows/node-types" {
		return nil
	}
	need := access.Edit
	if r.Method == "GET" || template == "/api/v1/workflows/templates" {
		need = access.View
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Workflows, need, "requires workflows:"+need.String())
}
func (p *policy) Workspace(ctx context.Context, a auth.Context, id string, min auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, id, min)
}
