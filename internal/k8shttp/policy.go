// Package k8shttp adapts the source Kubernetes HTTP router. Runtime services
// remain in k8s and k8s/monitor; host admission is an explicit dependency.
package k8shttp

import (
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
	"strings"
)

type RequestGuard func(*http.Request, auth.Context, string) error
type Policy interface {
	Authorize(*http.Request, auth.Context, string) error
}
type sharedPolicy struct {
	store  *state.Store
	guard  RequestGuard
	grants *access.GrantsRepo
}

func NewPolicy(store *state.Store, guard RequestGuard) Policy {
	if store == nil || guard == nil {
		return nil
	}
	return &sharedPolicy{store, guard, access.NewGrantsRepo(store)}
}
func human(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func (p *sharedPolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	template := strings.TrimPrefix(pattern, "/api/v1")
	outward := template == "/k8s/clusters/{id}/actions" || template == "/k8s/clusters/{id}/exec" || template == "/k8s/clusters/{id}/pod-http" || template == "/k8s/clusters/{id}/resource"
	agent := !human(a)
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: agent, RootWithheld: agent && !read && !outward}))
	admin := template == "/k8s/install" || template == "/k8s/clusters" || template == "/k8s/clusters/{id}" || template == "/k8s/clusters/import"
	if agent && !read && admin {
		return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
	}
	if e := p.guard(r, a, pattern); e != nil {
		return e
	}
	need := access.View
	switch {
	case template == "/k8s/install" || template == "/k8s/discover" || template == "/k8s/clusters/import":
		need = access.Admin
	case template == "/k8s/clusters" || template == "/k8s/clusters/{id}":
		if !read {
			need = access.Admin
		}
	case strings.HasPrefix(template, "/k8s/clusters/{id}/"):
		if strings.HasSuffix(template, "/test") && template == "/k8s/clusters/{id}/test" {
			need = access.View
		} else if strings.HasSuffix(template, "/exec") || strings.HasSuffix(template, "/k9s") || strings.HasSuffix(template, "/actions") || !read {
			need = access.Edit
		}
	case template == "/k8s/status" || template == "/k8s/monitor/overview" || strings.HasPrefix(template, "/k8s/monitor/fleet/"):
	default:
		return forbidden("route not permitted")
	}
	// Source feature_guard's root bypass precedes resource-policy loading. Root
	// withholding only changes helpers that expressly demand native authority.
	if a.EffectiveUser.IsRoot {
		return nil
	}
	if strings.HasPrefix(template, "/k8s/clusters/{id}") {
		path := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1")
		if tail, ok := strings.CutPrefix(path, "/k8s/clusters/"); ok {
			id := strings.Split(tail, "/")[0]
			if id != "" {
				policy, e := access.NewResourceAccessRepo(p.store).GetPolicy(r.Context(), access.K8sCluster, id)
				if e != nil {
					return e
				}
				if policy.Mode == access.Enforced {
					need = access.View
				}
			}
		}
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Kubernetes, need, "requires "+access.Kubernetes.String()+":"+need.String())
}
