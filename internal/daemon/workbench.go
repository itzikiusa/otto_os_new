package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/state"
	"otto/internal/workbench"
	"otto/internal/workbenchhttp"
	"strings"
)

func composeWorkbench(ctx context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus) (*borrowedHTTP, error) {
	if ctx == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || bus == nil {
		return nil, errors.New("Workbench composition requires actual shared state, authentication, grants, broadcast bus and lifetime")
	}
	leaf, e := workbenchhttp.New(workbenchhttp.Options{Repository: workbench.New(store), Store: store, Events: bus, Resolve: memoryHTTPResolve(tokens), Guard: workbenchHTTPGuard(policy)})
	if e != nil {
		return nil, e
	}
	return newBorrowedHTTP(ctx, leaf)
}
func workbenchHTTPGuard(policy authRoutePolicy) func(*http.Request, auth.Context, string) error {
	return func(r *http.Request, a auth.Context, pattern string) error {
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, pattern) {
			if e := policy.managedWrite(r, a); e != nil {
				return e
			}
		}
		if a.Scope != nil {
			if a.Scope.OTPPending {
				return forbidden("share requires email-OTP verification")
			}
			return forbidden("share token is scoped to a single session")
		}
		if !strings.HasPrefix(pattern, "/api/v1/workspaces/{ws}/workbench/") {
			return forbidden("route not permitted")
		}
		need := access.Edit
		if r.Method == http.MethodGet {
			need = access.View
		}
		return policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
	}
}
func dispatchWorkbench(next http.Handler, h *borrowedHTTP) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h != nil && workbenchhttp.Handles(r.URL.EscapedPath()) {
			h.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
