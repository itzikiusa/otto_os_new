// Package apiclienthttp adapts the source API-client routes to the rewrite's
// actual services. Authentication, credential ceilings and role policy remain
// required host dependencies, as in the other feature HTTP adapters.
package apiclienthttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

type Policy interface {
	Authorize(*http.Request, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
}
type Options struct {
	Events          *events.Bus
	Store           *state.Store
	Secrets         secrets.SecretStore
	Resolve         func(*http.Request) (auth.Context, error)
	Policy          Policy
	Executor        *apiclient.Executor
	Automations     *apiclient.AutomationEngine
	OpenAPIExporter func(context.Context, apiclient.Collection, []apiclient.Request) (map[string]any, error)
	CurlImporter    func(context.Context, string) (apiclient.ParsedCurl, error)
}
type handler struct {
	gaugeMu  sync.Mutex
	gauges   map[string]cachedGauge
	o        Options
	repo     *apiclient.Repository
	executor *apiclient.Executor
}

func New(o Options) (http.Handler, error) {
	if o.Events == nil || o.Store == nil || o.Secrets == nil || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("API-client HTTP requires owned state, secrets, authentication and actual request policy and events")
	}
	repo := apiclient.NewRepository(o.Store)
	executor := o.Executor
	if executor == nil {
		var err error
		executor, err = apiclient.NewExecutor(repo, o.Secrets, o.Events)
		if err != nil {
			return nil, err
		}
	}
	if executor.EventBus() != o.Events {
		return nil, errors.New("API-client executor and HTTP must share owned events bus")
	}
	if o.Automations != nil && !o.Automations.UsesExecutor(executor) {
		return nil, errors.New("API automation and HTTP must borrow the same executor")
	}
	return &handler{o: o, repo: repo, executor: executor}, nil
}

type route struct{ wid, id, resource, action, pattern, allow string }

func routeFor(path string) route {
	if path == "/api/v1/api-client/import-curl" {
		return route{resource: "import-curl", pattern: path, allow: "POST"}
	}
	tail, ok := strings.CutPrefix(path, "/api/v1/workspaces/")
	if !ok {
		return route{}
	}
	parts := strings.Split(tail, "/")
	// Axum's declared literal/template routes never admit an empty segment or
	// a trailing slash. Preserve escaped nonempty IDs without normalizing them.
	for _, part := range parts {
		if part == "" {
			return route{}
		}
	}
	if len(parts) < 3 || parts[0] == "" || parts[1] != "api-client" {
		return route{}
	}
	rt := route{wid: parts[0], resource: parts[2], pattern: "/api/v1/workspaces/{wid}/api-client/" + parts[2]}
	if len(parts) > 3 {
		rt.id = parts[3]
		rt.pattern += "/{id}"
	}
	if len(parts) > 4 {
		rt.action = parts[4]
		rt.pattern += "/" + rt.action
	}
	if len(parts) > 5 {
		return route{}
	}
	switch rt.resource {
	case "collections":
		if rt.id == "" {
			rt.allow = "GET,HEAD,POST"
		} else if rt.action == "openapi" {
			rt.allow = "GET,HEAD"
		} else if rt.action == "" {
			rt.allow = "PATCH,DELETE"
		}
	case "requests":
		if rt.id == "" {
			rt.allow = "GET,HEAD,POST"
		} else if rt.id == "summaries" && rt.action == "" {
			rt.allow = "GET,HEAD"
			rt.pattern = "/api/v1/workspaces/{wid}/api-client/requests/summaries"
		} else if rt.action == "execute" {
			rt.allow = "POST"
		} else if rt.action == "" {
			rt.allow = "GET,HEAD,PATCH,DELETE"
		}
	case "environments":
		if rt.id == "" {
			rt.allow = "GET,HEAD,POST"
		} else if rt.action == "activate" {
			rt.allow = "POST"
		} else if rt.action == "" {
			rt.allow = "PATCH,DELETE"
		}
	case "storage":
		if rt.id == "" {
			rt.allow = "GET,HEAD"
		} else if rt.id == "prune" && rt.action == "" {
			rt.allow = "POST"
			rt.pattern = "/api/v1/workspaces/{wid}/api-client/storage/prune"
		}
	case "cookies":
		if rt.id == "" {
			rt.allow = "GET,HEAD,DELETE"
		}
	case "history":
		if rt.id == "" {
			rt.allow = "GET,HEAD,DELETE"
		} else if rt.id == "summaries" && rt.action == "" {
			rt.allow = "GET,HEAD"
			rt.pattern = "/api/v1/workspaces/{wid}/api-client/history/summaries"
		} else if rt.action == "" {
			rt.allow = "GET,HEAD"
		}
	case "automations":
		if rt.id == "" {
			rt.allow = "GET,HEAD,POST"
		} else if rt.action == "run" || rt.action == "runs" {
			rt.allow = "POST"
		} else if rt.action == "" {
			rt.allow = "PATCH,DELETE"
		}
	case "automation-runs":
		if rt.action == "" {
			rt.allow = "GET,HEAD"
		} else if rt.id != "" && rt.action == "cancel" {
			rt.allow = "POST"
		}
	case "execute":
		if rt.id == "" {
			rt.allow = "POST"
		}
	case "overview":
		if rt.id == "" {
			rt.allow = "GET,HEAD"
		}
	case "responses":
		if rt.id != "" && rt.action == "raw" {
			rt.allow = "GET,HEAD"
		}
	}
	if rt.allow == "" {
		return route{}
	}
	return rt
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt := routeFor(r.URL.EscapedPath())
	if rt.pattern == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, rt.pattern)
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		if m == r.Method {
			allowed = true
		}
	}
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if a.MCPOnly {
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"})
		return
	}
	if a.Scope != nil {
		message := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: message})
		return
	}
	if e = h.o.Policy.Authorize(r, a, rt.pattern); e != nil {
		problem(w, r, e)
		return
	}
	// Global source feature admission precedes MethodRouter fallback.
	if !allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	for _, id := range []*string{&rt.wid, &rt.id} {
		decoded, e := url.PathUnescape(*id)
		if e != nil || !utf8.ValidString(decoded) {
			http.Error(w, "Invalid URL: Invalid UTF-8 in path", 400)
			return
		}
		*id = decoded
	}
	if executionRoute(rt) {
		h.serveExecution(w, r, rt, a)
		return
	}
	if rt.wid != "" {
		role := auth.Viewer
		if r.Method != "GET" && r.Method != "HEAD" || rt.resource == "automation-runs" || rt.resource == "responses" || rt.resource == "cookies" {
			role = auth.Editor
		}
		if e = h.o.Policy.Workspace(r.Context(), a, rt.wid, role); e != nil {
			problem(w, r, e)
			return
		}
	}
	h.serve(w, r, rt, a)
}
func (h *handler) serve(w http.ResponseWriter, r *http.Request, rt route, a auth.Context) {
	ctx := r.Context()
	switch rt.resource {
	case "cookies":
		if r.Method == "DELETE" {
			noContent(w, r, h.executor.ClearCookies(ctx, rt.wid, a.EffectiveUser.ID))
			return
		}
		rows, e := h.executor.ListCookies(ctx, rt.wid, a.EffectiveUser.ID)
		respond(w, r, rows, e)
	case "import-curl":
		var in apiclient.ImportCurlReq
		if !decode(w, r, "ImportCurlReq", &in) {
			return
		}
		if h.o.CurlImporter != nil {
			if v, err := h.o.CurlImporter(ctx, in.Curl); err == nil {
				respond(w, r, v, nil)
				return
			}
		}
		v, e := apiclient.ParseCurl(in.Curl)
		respond(w, r, v, e)
	case "collections":
		switch {
		case rt.action == "openapi":
			collections, e := h.repo.ListCollections(ctx, rt.wid)
			if e != nil {
				problem(w, r, e)
				return
			}
			var collection *apiclient.Collection
			for i := range collections {
				if collections[i].ID == rt.id {
					collection = &collections[i]
					break
				}
			}
			if collection == nil {
				problem(w, r, core.Error{Kind: core.NotFound, Detail: "api collection"})
				return
			}
			requests, e := h.repo.ListRequests(ctx, rt.wid, &rt.id)
			if e != nil {
				problem(w, r, e)
				return
			}
			var doc map[string]any
			if h.o.OpenAPIExporter != nil {
				if exported, expErr := h.o.OpenAPIExporter(ctx, *collection, requests); expErr == nil && exported != nil {
					doc = exported
				}
			}
			if doc == nil {
				doc = apiclient.CollectionToOpenAPI(*collection, requests)
			}
			respond(w, r, doc, nil)
		case r.Method == "GET" || r.Method == "HEAD":
			v, e := h.repo.ListCollections(ctx, rt.wid)
			respond(w, r, v, e)
		case r.Method == "DELETE":
			err := h.repo.DeleteCollection(ctx, rt.wid, rt.id)
			if err == nil {
				h.changed(rt.wid, "collection", rt.id, true)
			}
			noContent(w, r, err)
		default:
			var in apiclient.UpsertCollection
			if !decode(w, r, "UpsertApiCollectionReq", &in) {
				return
			}
			in.Name = strings.TrimSpace(in.Name)
			if r.Method == "POST" && in.Name == "" {
				problem(w, r, invalid("collection name must not be empty"))
				return
			}
			v, e := h.repo.SaveCollection(ctx, rt.wid, rt.id, in)
			if e == nil {
				h.changed(rt.wid, "collection", v.ID, false)
			}
			respond(w, r, v, e)
		}
	case "requests":
		switch {
		case rt.id == "summaries":
			v, e := h.repo.ListRequestSummaries(ctx, rt.wid, queryID(r, "collection_id"))
			respond(w, r, v, e)
		case r.Method == "GET" || r.Method == "HEAD":
			if rt.id == "" {
				v, e := h.repo.ListRequests(ctx, rt.wid, queryID(r, "collection_id"))
				respond(w, r, v, e)
			} else {
				v, e := h.repo.GetRequest(ctx, rt.wid, rt.id)
				if r.URL.Query().Get("shape") == "agent" {
					v = apiclient.ShapeRequestAgent(v)
				}
				respond(w, r, v, e)
			}
		case r.Method == "DELETE":
			err := h.repo.DeleteRequest(ctx, rt.wid, rt.id, h.o.Secrets)
			if err == nil {
				h.changed(rt.wid, "request", rt.id, true)
			}
			noContent(w, r, err)
		default:
			var in apiclient.UpsertRequest
			if !decode(w, r, "UpsertApiRequestReq", &in) {
				return
			}
			if r.Method == "POST" && strings.TrimSpace(in.Name) == "" {
				problem(w, r, invalid("request name must not be empty"))
				return
			}
			in.Name = strings.TrimSpace(in.Name)
			in.Method = strings.ToUpper(in.Method)
			if in.Headers == nil {
				in.Headers = []any{}
			}
			if in.Query == nil {
				in.Query = []any{}
			}
			if err := apiclient.ValidateExtras(in.Extras); err != nil {
				problem(w, r, err)
				return
			}
			provenance := requestProvenance(r)
			v, e := h.repo.SaveSecureRequestWithProvenance(ctx, rt.wid, rt.id, in, h.o.Secrets, &provenance)
			if e == nil {
				h.changed(rt.wid, "request", v.ID, false)
			}
			respond(w, r, v, e)
		}
	case "environments":
		switch {
		case r.Method == "GET" || r.Method == "HEAD":
			v, e := h.repo.ListEnvironments(ctx, rt.wid)
			respond(w, r, v, e)
		case rt.action == "activate":
			if e := h.repo.ActivateEnvironment(ctx, rt.wid, rt.id); e != nil {
				problem(w, r, e)
				return
			}
			v, e := h.repo.GetEnvironment(ctx, rt.wid, rt.id)
			if e == nil {
				h.changed(rt.wid, "environment", rt.id, false)
			}
			respond(w, r, v, e)
		case r.Method == "DELETE":
			err := h.repo.DeleteEnvironment(ctx, rt.wid, rt.id, h.o.Secrets)
			if err == nil {
				h.changed(rt.wid, "environment", rt.id, true)
			}
			noContent(w, r, err)
		default:
			var in apiclient.UpsertEnvironment
			if !decode(w, r, "UpsertApiEnvironmentReq", &in) {
				return
			}
			if r.Method == "POST" && strings.TrimSpace(in.Name) == "" {
				problem(w, r, invalid("environment name must not be empty"))
				return
			}
			v, e := h.repo.SaveEnvironment(ctx, rt.wid, rt.id, in, h.o.Secrets)
			if e == nil {
				h.changed(rt.wid, "environment", v.ID, false)
			}
			respond(w, r, v, e)
		}
	case "automations":
		switch {
		case r.Method == "GET" || r.Method == "HEAD":
			v, e := h.repo.ListAutomations(ctx, rt.wid)
			respond(w, r, v, e)
		case r.Method == "DELETE":
			err := h.repo.DeleteAutomation(ctx, rt.wid, rt.id)
			if err == nil {
				h.changed(rt.wid, "automation", rt.id, true)
			}
			noContent(w, r, err)
		default:
			var in apiclient.UpsertAutomation
			if !decode(w, r, "UpsertApiAutomationReq", &in) {
				return
			}
			v, e := h.repo.SaveAutomation(ctx, rt.wid, rt.id, in)
			if e == nil {
				h.changed(rt.wid, "automation", v.ID, false)
			}
			respond(w, r, v, e)
		}
	case "storage":
		if r.Method == "POST" {
			v, e := h.pruneStorage(ctx, rt.wid)
			respond(w, r, v, e)
		} else {
			v, e := h.storageGauge(ctx, rt.wid)
			respond(w, r, v, e)
		}
	case "history":
		if r.Method == "DELETE" {
			err := h.repo.ClearHistory(ctx, rt.wid)
			if err == nil {
				h.invalidateGauge(rt.wid)
			}
			noContent(w, r, err)
			return
		}
		if rt.id != "" && rt.id != "summaries" {
			v, e := h.repo.GetHistory(ctx, rt.wid, rt.id)
			respond(w, r, v, e)
			return
		}
		filter, e := parseHistoryQuery(r)
		if e != nil {
			problem(w, r, e)
			return
		}
		if rt.id == "summaries" {
			v, e := h.repo.ListHistorySummaries(ctx, rt.wid, filter)
			respond(w, r, v, e)
			return
		}
		v, e := h.repo.ListHistory(ctx, rt.wid, filter)
		respond(w, r, v, e)
	case "automation-runs":
		if rt.id == "" {
			v, e := h.repo.ListRuns(ctx, rt.wid, queryID(r, "automation_id"), queryID(r, "before"))
			respond(w, r, v, e)
		} else {
			var after *uint64
			if raw, ok := r.URL.Query()["after"]; ok {
				n, e := strconv.ParseUint(raw[len(raw)-1], 10, 64)
				if e != nil {
					problem(w, r, invalid("invalid after"))
					return
				}
				after = &n
			}
			v, e := h.repo.GetRun(ctx, rt.wid, rt.id, after)
			respond(w, r, v, e)
		}
	case "execute":
		var in apiclient.ExecuteRequest
		if !decode(w, r, "ExecuteApiReq", &in) {
			return
		}
		provenance := requestProvenance(r)
		agent := isAgentCredential(a, provenance)
		v, e := h.executor.ExecuteFor(ctx, rt.wid, apiclient.Actor{UserID: a.EffectiveUser.ID, Agent: agent, Provenance: &provenance}, in)
		respond(w, r, v, e)
	case "responses":
		raw, ct, e := h.executor.RawBody(rt.wid, a.EffectiveUser.ID, rt.id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if ct != nil {
			w.Header().Set("Content-Type", *ct)
		}
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(200)
		if r.Method != "HEAD" {
			_, _ = w.Write(raw)
		}
	case "overview":
		v, e := h.overview(r, rt.wid)
		respond(w, r, v, e)
	}
}
func invalid(message string) error { return core.Error{Kind: core.Invalid, Detail: message} }
func queryID(r *http.Request, key string) *string {
	if v, ok := r.URL.Query()[key]; ok && len(v) > 0 {
		copy := v[len(v)-1]
		return &copy
	}
	return nil
}
func parseHistoryQuery(r *http.Request) (apiclient.HistoryQuery, error) {
	q := r.URL.Query()
	f := apiclient.HistoryQuery{Limit: 100, Q: q.Get("q"), RequestID: q.Get("request_id"), Source: q.Get("source")}
	if v, ok := q["limit"]; ok {
		n, e := strconv.ParseInt(v[len(v)-1], 10, 64)
		if e != nil {
			return f, invalid("invalid limit")
		}
		f.Limit = max(1, min(n, 500))
	}
	if v, ok := q["status"]; ok {
		n, e := strconv.ParseInt(v[len(v)-1], 10, 64)
		if e != nil {
			return f, invalid("invalid status")
		}
		f.Status = &n
	}
	return f, nil
}
func respond(w http.ResponseWriter, r *http.Request, value any, e error) {
	if e != nil {
		problem(w, r, e)
		return
	}
	writeJSON(w, r, 200, value)
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	writeJSON(w, r, status, p)
}
func noContent(w http.ResponseWriter, r *http.Request, e error) {
	if e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(204)
}
func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	raw, e := json.Marshal(value)
	if e != nil {
		status = 500
		raw = []byte(`{"code":"internal","message":"internal: response serialization failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}

func (h *handler) changed(wid, kind, id string, deleted bool) {
	_, _ = h.o.Events.Publish(events.ApiClientChanged{WorkspaceID: wid, Kind: kind, ID: &id, Deleted: deleted})
}
