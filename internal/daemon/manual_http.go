package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/mcp/caller"
	"otto/internal/telemetryrequest"
	"strings"
)

func manualRoute(path string) (authRoute, access.Feature, bool) {
	for _, family := range []struct {
		routes  []authRoute
		feature access.Feature
	}{{repoRulesRoutes, access.Context}, {findingManualRoutes, access.Git}, {networkProfileRoutes, access.Connections}, {e2eSeedRoutes, ""}} {
		for _, route := range family.routes {
			if matchedRoute(path, route.path) {
				return route, family.feature, true
			}
		}
	}
	return authRoute{}, "", false
}

// The original synchronous leaves still own body extraction, roles and writes.
// Source Router::layer also guards method fallback. Gin's shared NoMethod does
// not do that for these families, so only their unsupported methods run this
// same source admission matrix before returning 405, without calling a handler.
func composeManualHTTP(ctx context.Context, router http.Handler, tokens *auth.Repo, policy authRoutePolicy) (*borrowedHTTP, error) {
	if tokens == nil || policy.store == nil || !tokens.UsesStore(policy.store) || policy.grants == nil || !policy.grants.UsesStore(policy.store) {
		return nil, errors.New("manual HTTP requires actual same-state authentication and grants")
	}
	resolve := memoryHTTPResolve(tokens)
	leaf := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, feature, found := manualRoute(r.URL.EscapedPath())
		supported := false
		for _, method := range route.methods {
			supported = supported || method == r.Method
		}
		if !found || supported {
			router.ServeHTTP(w, r)
			return
		}
		a, e := resolve(r)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		if !scratchPathAllowed(r.URL.EscapedPath()) {
			w.WriteHeader(404)
			return
		}
		if a.MCPOnly {
			WriteProblem(w, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		read := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
		// Source policy::is_gate_decision classifies every write to /approve as
		// human-only, including unsupported write methods. Reads remain untagged.
		if !read && feature == access.Git && strings.HasSuffix(route.path, "/approve") && !caller.IsHuman(a) {
			WriteProblem(w, forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"))
			return
		}
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, route.path) {
			if e = policy.managedWrite(r, a); e != nil {
				WriteProblem(w, e)
				return
			}
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			WriteProblem(w, forbidden(detail))
			return
		}
		need := access.Edit
		if r.Method == http.MethodGet {
			need = access.View
		}
		if feature != "" {
			if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, feature, need, "requires "+string(feature)+":"+need.String()); e != nil {
				WriteProblem(w, e)
				return
			}
		}
		w.Header().Set("Allow", strings.Join(route.methods, ","))
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	return newBorrowedHTTP(ctx, leaf)
}

// Only these reviewed synchronous route families enter this lifetime owner;
// unrelated public and self-authenticated routes retain their existing dispatch.
func dispatchManualHTTP(next http.Handler, owner *borrowedHTTP) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if route, _, found := manualRoute(r.URL.EscapedPath()); found {
			telemetryrequest.SelectedRoute(r, originalSelectedTemplate(route.path))
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
