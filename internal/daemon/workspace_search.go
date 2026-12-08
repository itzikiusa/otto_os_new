package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/sourceform"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"otto/internal/workspacesearch"
	"strconv"
	"strings"
	"unicode/utf8"
)

func workspaceSearchPath(path string) bool {
	p := strings.Split(path, "/")
	return len(p) == 6 && p[1] == "api" && p[2] == "v1" && p[3] == "workspaces" && p[4] != "" && p[5] == "search"
}
func composeWorkspaceSearch(ctx context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, v *vaultRuntime, m *memoryRuntime) (*borrowedHTTP, error) {
	if store == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || v == nil || m == nil || !m.available(store) {
		return nil, errors.New("workspace search requires actual shared state, token authority, grants, Vault and Memory")
	}
	service, e := workspacesearch.New(store, v.engine, m.service)
	if e != nil {
		return nil, e
	}
	resolve := memoryHTTPResolve(tokens)
	return newBorrowedHTTP(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, e := resolve(r)
		if e != nil {
			workspaceSearchProblem(w, r, e)
			return
		}
		if !scratchPathAllowed(r.URL.EscapedPath()) {
			w.WriteHeader(404)
			return
		}
		if a.MCPOnly {
			workspaceSearchProblem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, "/api/v1/workspaces/{id}/search") {
			if e = policy.managedWrite(r, a); e != nil {
				workspaceSearchProblem(w, r, e)
				return
			}
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			workspaceSearchProblem(w, r, forbidden(detail))
			return
		}
		if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, access.View, "requires agents:view"); e != nil {
			workspaceSearchProblem(w, r, e)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET,HEAD")
			w.WriteHeader(405)
			return
		}
		ws, e := url.PathUnescape(strings.Split(r.URL.EscapedPath(), "/")[4])
		if e != nil || !utf8.ValidString(ws) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
			return
		}
		query := ""
		seen := false
		for _, p := range sourceform.Pairs(r.URL.RawQuery) {
			if p.Key == "q" {
				if seen {
					httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `q`")
					return
				}
				seen = true
				query = p.Value
			}
		}
		hits, e := service.Search(r.Context(), a.EffectiveUser, ws, query)
		if e != nil {
			workspaceSearchProblem(w, r, e)
			return
		}
		raw, e := orderedjson.Marshal(hits)
		if e != nil {
			workspaceSearchProblem(w, r, e)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(200)
		if r.Method != "HEAD" {
			_, _ = w.Write(raw)
		}
	}))
}
func dispatchWorkspaceSearch(next http.Handler, owner *borrowedHTTP) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner != nil && workspaceSearchPath(r.URL.EscapedPath()) {
			telemetryrequest.SelectedRoute(r, "/api/v1/workspaces/{id}/search")
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func workspaceSearchProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, value := core.AsProblem(e)
	raw, _ := orderedjson.Marshal(value)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
