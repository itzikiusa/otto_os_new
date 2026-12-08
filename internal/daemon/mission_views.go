package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/mission"
	"otto/internal/missionhttp"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

// missionViewsRuntime owns only aggregate cache and accepted HTTP IO. It borrows
// the real Workgraph/projector, manager, usage/budgets, state and event owners.
type missionViewsRuntime struct {
	http    *borrowedHTTP
	service *mission.Service
	graph   *workgraphRuntime
}

func composeMissionViews(parent context.Context, s *state.Store, tokens *auth.Repo, p authRoutePolicy, m *sessionmanager.Manager, bus *events.Bus, g *workgraphRuntime, u *usageRuntime) (*missionViewsRuntime, error) {
	if parent == nil || s == nil || tokens == nil || !tokens.UsesStore(s) || p.store != s || p.grants == nil || !p.grants.UsesStore(s) || m == nil || !m.UsesStore(s) || !m.UsesEvents(bus) || g == nil || g.ctx == nil || g.ctx.Err() != nil || g.graph == nil || !g.graph.DependenciesMatch(s, bus) || g.projector == nil || !g.projector.ActiveFor(g.graph) || u == nil || u.ctx == nil || u.ctx.Err() != nil || u.budgets == nil || !u.budgets.UsesStore(s) {
		return nil, errors.New("Mission views require actual live same-state manager, events, Workgraph projector, usage/budgets and auth/grants")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, s)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	service, e := mission.New(s, m, u.budgets)
	if e != nil {
		return nil, e
	}
	resolve := memoryHTTPResolve(tokens)
	guard := func(r *http.Request, a auth.Context, pattern string) error {
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}

		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, pattern) {
			if e := p.managedWrite(r, a); e != nil {
				return e
			}
		}
		if a.Scope != nil {
			if a.Scope.OTPPending {
				return forbidden("share requires email-OTP verification")
			}
			return forbidden("share token is scoped to a single session")
		}
		need := access.Edit
		if r.Method == "GET" && pattern != "/api/v1/mission-views/{id}" {
			need = access.View
		}
		return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
	}
	leaf, e := missionhttp.New(missionhttp.Options{Service: service, Store: s, Resolve: resolve, Guard: guard})
	if e != nil {
		return nil, e
	}
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !scratchPathAllowed(r.URL.EscapedPath()) {
			if _, e := resolve(r); e != nil {
				status, p := core.AsProblem(e)
				writeJSON(w, r, status, p)
				return
			}
			w.WriteHeader(404)
			return
		}
		leaf.ServeHTTP(w, r)
	})
	owned, e := newBorrowedHTTP(parent, wrapped)
	if e != nil {
		return nil, e
	}
	return &missionViewsRuntime{owned, service, g}, nil
}
func (r *missionViewsRuntime) Close() {
	if r != nil {
		r.http.Close()
	}
}
func dispatchMissionViews(next http.Handler, runtime *missionViewsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && missionhttp.Handles(r.URL.EscapedPath()) {
			runtime.http.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
