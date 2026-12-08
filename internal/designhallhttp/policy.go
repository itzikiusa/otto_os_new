package designhallhttp

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/designhall"
	"otto/internal/identity"
	"otto/internal/state"
	"strings"
)

type RequestGuard func(*http.Request, auth.Context, string) error
type Policy struct {
	store  *state.Store
	guard  RequestGuard
	roles  *access.RoleChecker
	grants *access.GrantsRepo
}

func NewPolicy(s *state.Store, g RequestGuard) *Policy {
	if s == nil || s.Reader == nil || s.Writer == nil || g == nil {
		return nil
	}
	return &Policy{s, g, access.NewRoleChecker(s), access.NewGrantsRepo(s)}
}
func human(a auth.Context) bool {
	return a.Scope == nil && !a.MCPOnly && !a.MCPInternal && a.MCPSessionID == nil && a.ManagedSessionID == nil
}
func (p *Policy) admit(r *http.Request, a auth.Context, path string) error {
	if a.MCPOnly {
		return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	isHuman := human(a)
	read := readMethod(r) || r.Method == "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !isHuman, RootWithheld: !isHuman && !read}))
	if strings.HasSuffix(path, "/approve") && !isHuman {
		return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
	}
	if e := p.guard(r, a, path); e != nil {
		return e
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return forbidden("share requires email-OTP verification")
		}
		return forbidden("share token is scoped to a single session")
	}
	need := access.Edit
	if r.Method == "GET" {
		need = access.View
	}
	if strings.HasPrefix(path, "/design/admin/") {
		need = access.Admin
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Design, need, "requires design:"+need.String())
}
func (p *Policy) workspace(ctx context.Context, u identity.User, id string, min auth.Role) error {
	return p.roles.Check(ctx, u, id, min)
}
func (h *Handler) artifact(r *http.Request, u identity.User, id string, min auth.Role) (designhall.DesignArtifact, error) {
	a, e := h.o.Service.Store().RequireArtifact(r.Context(), id)
	if e == nil {
		e = h.o.Policy.workspace(r.Context(), u, a.WorkspaceID, min)
	}
	return a, e
}
func (h *Handler) project(r *http.Request, u identity.User, id string, min auth.Role) (designhall.DesignProject, error) {
	p, e := h.o.Service.Store().GetProject(r.Context(), id)
	if e != nil {
		return designhall.DesignProject{}, e
	}
	if p == nil {
		return designhall.DesignProject{}, notFound("design project " + id)
	}
	return *p, h.o.Policy.workspace(r.Context(), u, p.WorkspaceID, min)
}
func (h *Handler) visible(r *http.Request, u identity.User, id *string) (*[]string, error) {
	if id != nil {
		if e := h.o.Policy.workspace(r.Context(), u, *id, auth.Viewer); e != nil {
			return nil, e
		}
		v := []string{*id}
		return &v, nil
	}
	if u.IsRoot {
		return nil, nil
	}
	all, e := h.o.Service.Store().KnownWorkspaces(r.Context())
	if e != nil {
		return nil, e
	}
	v := []string{}
	for _, w := range all {
		if h.o.Policy.workspace(r.Context(), u, w, auth.Viewer) == nil {
			v = append(v, w)
		}
	}
	return &v, nil
}

// Admit exposes the same source Design guard to the Site Studio subrouter.
func (p *Policy) Admit(r *http.Request, a auth.Context, path string) error {
	return p.admit(r, a, path)
}

// Workspace retains the concrete role checker used by ordinary Design routes.
func (p *Policy) Workspace(ctx context.Context, u identity.User, id string, min auth.Role) error {
	return p.workspace(ctx, u, id, min)
}

// UsesStore prevents composition against a policy for a different profile.
func (p *Policy) UsesStore(s *state.Store) bool { return p != nil && p.guard != nil && p.store == s }
