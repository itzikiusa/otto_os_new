package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsessions"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/serdejson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionshttp"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"otto/internal/workspaces"
	"path/filepath"
	"reflect"
	"strings"
	"unicode/utf8"
)

type directPlanner interface {
	Orchestrate(context.Context, orchestrator.OrchestrateRequest, orchestrator.Context) (orchestrator.OrchestrateResponse, error)
}
type orchestratorHTTPRuntime struct {
	*borrowedHTTP
	store         *state.Store
	manager       *sessionmanager.Manager
	planner       directPlanner
	sessionPolicy sessionshttp.Policy
	profiles      *connectionshttp.PlanConnections
	providers     *meta.Registry
	trust         *sessionmanager.TrustStore
	resolve       func(*http.Request) (auth.Context, error)
	policy        authRoutePolicy
}

func composeOrchestratorHTTP(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, providers *meta.Registry, connections *connectionsessions.Runtime, planner directPlanner, options BootOptions) (*orchestratorHTTPRuntime, error) {
	if parent == nil || store == nil || !tokens.UsesStore(store) || policy.store != store || !policy.grants.UsesStore(store) || manager == nil || !manager.UsesStore(store) || providers == nil || !manager.UsesProviders(providers) || !connections.UsesHost(store, manager) || nilOrchestratorDependency(planner) || nilOrchestratorDependency(options.Secrets) || options.Home == nil {
		return nil, errors.New("direct orchestrator HTTP requires actual shared lifetime/state/auth/manager/registry/connections/planner/secrets/HOME")
	}
	home, ok := options.Home()
	if !ok || !filepath.IsAbs(home) || !manager.UsesHome(home) {
		return nil, errors.New("direct orchestrator HTTP requires captured actual manager HOME")
	}
	profiles, e := connectionshttp.NewPlanConnections(connectionsrepo.New(store), options.Secrets, connectionshttp.NewPolicy(store), connections.Open)
	if e != nil {
		return nil, e
	}
	owner := &orchestratorHTTPRuntime{store: store, manager: manager, planner: planner, sessionPolicy: sessionshttp.NewPolicy(store, func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) }), profiles: profiles, providers: providers, trust: sessionmanager.NewTrustStore(home), resolve: activitySummaryResolve(tokens), policy: policy}
	borrowed, e := newBorrowedHTTP(parent, http.HandlerFunc(owner.serve))
	if e != nil {
		return nil, e
	}
	owner.borrowedHTTP = borrowed
	return owner, nil
}
func orchestratorRoute(path string) (string, string, string, bool) {
	parts := strings.Split(path, "/")
	if len(parts) != 6 && len(parts) != 7 {
		return "", "", "", false
	}
	if parts[0] != "" || parts[1] != "api" || parts[2] != "v1" || parts[3] != "workspaces" || parts[4] == "" || parts[5] != "orchestrate" || len(parts) == 7 && parts[6] != "execute" {
		return "", "", "", false
	}
	workspace, e := url.PathUnescape(parts[4])
	if e != nil {
		return "", "", "", false
	}
	pattern := "/api/v1/workspaces/{id}/orchestrate"
	if len(parts) == 7 {
		pattern += "/execute"
	}
	return workspace, strings.Join(parts[5:], "/"), pattern, true
}
func dispatchOrchestrator(next http.Handler, owner *orchestratorHTTPRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, pattern, ok := orchestratorRoute(r.URL.EscapedPath()); ok && owner != nil {
			telemetryrequest.SelectedRoute(r, pattern)
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func orchestrationBody[T any](w http.ResponseWriter, r *http.Request, parse func([]byte) (T, *serdejson.Error)) (T, bool) {
	var out T
	_, ok := httpjson.DecodeField(w, r, httpjson.Field{Decode: func(raw []byte) (int, *serdejson.Error) { value, e := parse(raw); out = value; return len(raw), e }})
	return out, ok
}
func (r *orchestratorHTTPRuntime) serve(w http.ResponseWriter, q *http.Request) {
	workspace, action, _, ok := orchestratorRoute(q.URL.EscapedPath())
	if !ok {
		http.NotFound(w, q)
		return
	}
	problem := func(e error) { status, value := core.AsProblem(e); writeJSON(w, q, status, value) }
	actor, e := r.resolve(q)
	if e != nil {
		problem(e)
		return
	}
	if workspace == "scratch" {
		w.WriteHeader(404)
		return
	}
	if actor.MCPOnly {
		problem(forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return
	}
	if e = r.policy.managedWrite(q, actor); e != nil {
		problem(e)
		return
	}
	if actor.Scope != nil {
		message := "share token is scoped to a single session"
		if actor.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		problem(forbidden(message))
		return
	}
	if e = r.policy.grants.CheckGlobal(q.Context(), actor.EffectiveUser, access.Agents, access.Edit, "requires agents:edit"); e != nil {
		problem(e)
		return
	}
	if q.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	if !utf8.ValidString(workspace) {
		httpjson.Text(w, 400, "Invalid UTF-8 in `id`")
		return
	}
	var request orchestrator.OrchestrateRequest
	var plan orchestrator.ExecutePlanRequest
	if action == "orchestrate" {
		request, ok = orchestrationBody(w, q, orchestrator.ParseOrchestrateRequest)
	} else {
		plan, ok = orchestrationBody(w, q, orchestrator.ParseExecutePlanRequest)
	}
	if !ok {
		return
	}
	if e = access.NewRoleChecker(r.store).Check(q.Context(), actor.EffectiveUser, workspace, auth.Editor); e != nil {
		problem(e)
		return
	}
	ws, e := workspaces.New(r.store).Get(q.Context(), workspace)
	if e != nil {
		problem(e)
		return
	}
	if action == "orchestrate" {
		_ = r.trust.Ensure("claude", ws.RootPath)
	}
	facts, e := r.facts(q.Context(), actor, ws)
	if e != nil {
		problem(e)
		return
	}
	if action == "orchestrate" {
		response, e := r.planner.Orchestrate(q.Context(), request, facts)
		if e != nil {
			problem(e)
			return
		}
		writeJSON(w, q, 200, response)
		return
	}
	if e = orchestrator.ValidatePlan(plan.Plan, facts, facts.AllowedProviders()); e != nil {
		problem(e)
		return
	}
	effects := &orchestratorPlanSpawner{owner: r, actor: actor, workspace: workspace}
	writeJSON(w, q, 200, orchestrator.Execute(q.Context(), plan.Plan, effects, sessionshttp.NewPlanIO(r.manager, r.sessionPolicy, actor, workspace)))
}
func (r *orchestratorHTTPRuntime) facts(ctx context.Context, a auth.Context, ws workspaces.Workspace) (orchestrator.Context, error) {
	rows, e := r.sessionPolicy.InputAgents(ctx, a, ws.ID)
	if e != nil {
		return orchestrator.Context{}, e
	}
	connections, e := r.profiles.ListFor(ctx, a, ws.ID)
	if e != nil {
		return orchestrator.Context{}, e
	}
	facts := orchestrator.Context{Sessions: []orchestrator.SessionContext{}, Connections: []orchestrator.ConnectionContext{}, CWD: ws.RootPath, AvailableProviders: r.providers.Names()}
	for _, row := range rows {
		facts.Sessions = append(facts.Sessions, orchestrator.SessionContext{ID: row.ID, Provider: row.Provider, Title: row.Title, Status: string(row.Status)})
	}
	for _, conn := range connections {
		facts.Connections = append(facts.Connections, orchestrator.ConnectionContext{ID: conn.ID, Name: conn.Name, Kind: conn.Kind.String()})
	}
	raw, _ := settings.New(r.store).Get(ctx, settings.DefaultProviderKey)
	var global any
	_ = json.Unmarshal(raw, &global)
	facts.DefaultProvider = meta.ResolveProvider([]string{meta.WorkspaceDefault(ws.Settings), meta.GlobalDefault(global)})
	return facts, nil
}

type orchestratorPlanSpawner struct {
	owner     *orchestratorHTTPRuntime
	actor     auth.Context
	workspace string
}

func (p *orchestratorPlanSpawner) SpawnAgent(ctx context.Context, provider string) (string, error) {
	ws, e := workspaces.New(p.owner.store).Get(ctx, p.workspace)
	if e != nil {
		return "", e
	}
	session, e := p.owner.manager.Create(ctx, ws, p.actor.EffectiveUser.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, nil)
	return session.ID, e
}
func (p *orchestratorPlanSpawner) OpenConnection(ctx context.Context, id string) (string, error) {
	return p.owner.profiles.OpenFor(ctx, p.actor, id, p.workspace)
}

func nilOrchestratorDependency(value any) bool {
	if value == nil {
		return true
	}
	kind := reflect.ValueOf(value)
	switch kind.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return kind.IsNil()
	}
	return false
}
