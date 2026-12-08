package sessionshttp

import (
	"context"
	"net/http"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
)

// RequestGuard must resolve actual managed-session read-only state and host
// restrictions. The constructor fails closed when it has no such resolver.
type RequestGuard func(*http.Request, auth.Context, string) error
type sharedPolicy struct {
	roles     *access.RoleChecker
	grants    *access.GrantsRepo
	resources *resourceaccess.Checker
	policies  *access.ResourceAccessRepo
	sessions  *sessionsrepo.Repo
	guard     RequestGuard
	users     *identity.Repo
}

func NewPolicy(store *state.Store, guard RequestGuard) Policy {
	if store == nil || guard == nil {
		return nil
	}
	return &sharedPolicy{access.NewRoleChecker(store), access.NewGrantsRepo(store), resourceaccess.New(store), access.NewResourceAccessRepo(store), sessionsrepo.New(store), guard, identity.New(store)}
}
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func ownAgent(a auth.Context) *string {
	if a.ManagedSessionID != nil {
		return a.ManagedSessionID
	}
	return a.MCPSessionID
}
func human(a auth.Context) bool { return ownAgent(a) == nil && !a.MCPOnly && a.Scope == nil }
func (p *sharedPolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human(a), RootWithheld: !human(a) && !read}))
	if !read && (pattern == "/api/v1/app/kill-sessions" || strings.HasPrefix(pattern, "/api/v1/admin/sessions/")) && !human(a) {
		return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
	}
	if e := p.guard(r, a, pattern); e != nil {
		return e
	}
	// This policy belongs to the explicit routes implemented by this package.
	// An unreviewed template must never inherit the ordinary Agents Edit arm.
	if !knownPolicyTemplate(pattern) {
		return forbidden("route not permitted")
	}
	// Scoped shares bypass feature grants entirely. Admission already applied the
	// exact method/id/role allow-list, before calling this policy.
	if a.Scope != nil {
		return nil
	}
	feature, need := access.Agents, access.Edit
	if (pattern == "/api/v1/sessions/{id}/control" || pattern == "/api/v1/sessions/{id}/control/requests") && (r.Method == "GET" || r.Method == "HEAD") {
		need = access.View
	}
	if pattern == "/api/v1/sessions/{id}/network" {
		feature, need = access.Connections, access.Edit
		if r.Method == http.MethodGet {
			need = access.View
		}
	}
	if pattern == "/api/v1/admin/sessions" || strings.HasPrefix(pattern, "/api/v1/admin/sessions/") {
		return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Users, access.Admin, "requires users:admin")
	}
	if pattern == "/api/v1/sessions" || pattern == "/api/v1/workspaces/{id}/sessions" && r.Method == "GET" || pattern == "/api/v1/sessions/{id}" && r.Method == "GET" || (strings.HasSuffix(pattern, "/slash-commands") || strings.Contains(pattern, "/files/") && r.Method == http.MethodGet) || pattern == "/api/v1/sessions/{id}/screen" || pattern == "/api/v1/sessions/{id}/wait" {
		need = access.View
	}
	// The source root bypass occurs before any bound-row lookup. For non-root,
	// only these exact routes borrow the enforced resource's page feature.
	if !a.EffectiveUser.IsRoot {
		switch pattern {
		case "/api/v1/sessions/{id}", "/api/v1/sessions/{id}/input", "/api/v1/sessions/{id}/restart", "/api/v1/sessions/{id}/archive", "/api/v1/sessions/{id}/unarchive", "/api/v1/sessions/{id}/kill":
			parts := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1/"), "/")
			row, e := p.sessions.Get(r.Context(), parts[1])
			if e != nil {
				return e
			}
			if b, ok := resourceaccess.Binding(row); ok {
				policy, e := p.policies.GetLivePolicy(r.Context(), b.Resource.Kind, b.Resource.ID)
				if e != nil {
					return e
				}
				if policy.Mode == access.Enforced {
					feature, need = access.Connections, access.View
					switch b.Resource.Kind {
					case access.K8sCluster:
						feature = access.Kubernetes
					case access.AWSAccount:
						feature = access.Aws
					case access.MCPServer:
						feature = access.Mcp
					case access.Connection:
						if b.Operation == "db_query" {
							feature = access.Database
						}
					}
				}
			}
		}
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, feature, need, "requires "+feature.String()+":"+need.String())
}
func (p *sharedPolicy) Workspace(ctx context.Context, a auth.Context, id string, role auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, id, role)
}
func (p *sharedPolicy) Session(ctx context.Context, a auth.Context, s sessionmodel.Session) error {
	if e := p.resources.Check(ctx, a.EffectiveUser, s); e != nil {
		return e
	}
	if !access.SessionOwnerOrAdmin(ctx, p.roles, a.EffectiveUser, s.WorkspaceID, s.CreatedBy) {
		return forbidden("not the session owner or a workspace admin")
	}
	return nil
}
func (p *sharedPolicy) Visible(ctx context.Context, a auth.Context, rows []sessionmodel.Session) []sessionmodel.Session {
	return p.resources.CheckMany(ctx, a.EffectiveUser, rows)
}

// Input is the source alternate-input boundary, which reloads identity and
// Editor authority before owner/resource checks. Lifecycle uses Session instead.
func (p *sharedPolicy) Input(ctx context.Context, a auth.Context, s sessionmodel.Session) error {
	current, e := p.users.Get(ctx, a.EffectiveUser.ID)
	if e != nil {
		return e
	}
	if current.Disabled {
		return forbidden("account disabled")
	}
	role, e := p.roles.RoleOf(ctx, current, s.WorkspaceID)
	if e != nil {
		return e
	}
	if role == nil || (*role != auth.Editor && *role != auth.Admin) {
		return forbidden("workspace Editor access is required for session input")
	}
	if !current.IsRoot && current.ID != s.CreatedBy && *role != auth.Admin {
		return forbidden("not the session owner or a workspace admin")
	}
	return p.resources.Check(ctx, current, s)
}

func knownPolicyTemplate(pattern string) bool {
	switch pattern {
	case "/api/v1/sessions/{id}/control/requests", "/api/v1/sessions/{id}/control/requests/{request_id}/answer", "/api/v1/sessions/{id}/control", "/api/v1/sessions/{id}/control/attach", "/api/v1/sessions/{id}/control/turn", "/api/v1/sessions/{id}/control/interrupt", "/api/v1/sessions/{id}/control/resume":
		return true
	case "/api/v1/sessions/{id}/files/browse", "/api/v1/sessions/{id}/files/read", "/api/v1/sessions/{id}/slash-commands", "/api/v1/sessions/{id}/network":
		return true
	case "/api/v1/workspaces/{id}/broadcast", "/api/v1/workspaces/{id}/relay", "/api/v1/workspaces/{id}/sessions", "/api/v1/workspaces/{id}/sessions/open", "/api/v1/sessions", "/api/v1/sessions/bulk", "/api/v1/sessions/{id}", "/api/v1/sessions/{id}/restart", "/api/v1/sessions/{id}/resume", "/api/v1/sessions/{id}/archive", "/api/v1/sessions/{id}/unarchive", "/api/v1/sessions/{id}/kill", "/api/v1/sessions/{id}/screen", "/api/v1/sessions/{id}/input", "/api/v1/sessions/{id}/message", "/api/v1/sessions/{id}/wait", "/api/v1/app/kill-sessions", "/api/v1/admin/sessions", "/api/v1/admin/sessions/{id}/terminate", "/api/v1/admin/sessions/{id}/remove":
		return true
	default:
		return false
	}
}

// InputAgents preserves source InputAuthority's per-request reload and batched
// resource authorization. Delayed submit still rechecks Input for each target.
func (p *sharedPolicy) InputAgents(ctx context.Context, a auth.Context, workspace string) ([]sessionmodel.Session, error) {
	current, e := p.users.Get(ctx, a.EffectiveUser.ID)
	if e != nil || current.Disabled {
		return []sessionmodel.Session{}, nil
	}
	role, e := p.roles.RoleOf(ctx, current, workspace)
	if e != nil || role == nil || (*role != auth.Editor && *role != auth.Admin) {
		return []sessionmodel.Session{}, nil
	}
	archived, kind := false, "agent"
	rows, e := p.sessions.ListFiltered(ctx, []sessionsrepo.Scope{{WorkspaceID: workspace}}, sessionsrepo.ListFilter{Archived: &archived, Kind: &kind})
	if e != nil {
		return nil, e
	}
	candidates := make([]sessionmodel.Session, 0, len(rows))
	for _, row := range rows {
		if row.Kind != sessionmodel.Agent || (row.Status != sessionmodel.Running && row.Status != sessionmodel.Working && row.Status != sessionmodel.Idle) {
			continue
		}
		if AgentMessageRule(ownAgent(a), row) != nil {
			continue
		}
		if !current.IsRoot && current.ID != row.CreatedBy && *role != auth.Admin {
			continue
		}
		candidates = append(candidates, row)
	}
	return p.resources.CheckMany(ctx, current, candidates), nil
}
