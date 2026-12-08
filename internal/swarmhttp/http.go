// Package swarmhttp adapts the pinned Swarm HTTP contracts to the actual
// selected runtime. Dependencies are borrowed; constructors start no workers.
package swarmhttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/product"
	"otto/internal/swarm"
	swruntime "otto/internal/swarm/runtime"
)

type Options struct {
	Runtime *swruntime.Host
	Auth    *auth.Repo
	Product *product.Service
	RepoReader RepoReader
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type Handler struct {
	options  Options
	bindings swruntime.Bindings
	roles    *access.RoleChecker
	grants   *access.GrantsRepo
}

func New(o Options) (*Handler, error) {
	b := o.Runtime.Bindings()
	if b.Store == nil || b.Repository == nil || b.Service == nil || b.Manager == nil || b.Events == nil || !o.Auth.UsesStore(b.Store) || o.Product == nil || !o.Product.UsesRepository(b.Products) || o.RepoReader == nil || !o.RepoReader.UsesStore(b.Store) || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("swarm HTTP requires the actual selected runtime, authentication, Product, Git and original credential guard")
	}
	return &Handler{o, b, access.NewRoleChecker(b.Store), access.NewGrantsRepo(b.Store)}, nil
}

type route struct{ method, template, operation string }

var routes = []route{
	{"GET", "/workspaces/{id}/swarm/swarms", "swarms"}, {"POST", "/workspaces/{id}/swarm/swarms", "create-swarm"},
	{"GET", "/swarm/swarms/{sid}", "swarm"}, {"PATCH", "/swarm/swarms/{sid}", "update-swarm"},
	{"GET", "/swarm/swarms/{sid}/agents", "agents"}, {"POST", "/swarm/swarms/{sid}/agents", "create-agent"},
	{"PATCH", "/swarm/agents/{aid}", "update-agent"}, {"DELETE", "/swarm/agents/{aid}", "delete-agent"},
	{"GET", "/swarm/swarms/{sid}/projects", "projects"}, {"POST", "/swarm/swarms/{sid}/projects", "create-project"},
	{"PATCH", "/swarm/projects/{pid}", "update-project"},
	{"GET", "/swarm/projects/{pid}/tasks", "tasks"}, {"POST", "/swarm/projects/{pid}/tasks", "create-task"},
	{"GET", "/swarm/swarms/{sid}/tasks", "swarm-tasks"},
	{"PATCH", "/swarm/tasks/{tid}", "update-task"}, {"DELETE", "/swarm/tasks/{tid}", "delete-task"},
	{"GET", "/swarm/tasks/{tid}/story", "task-story"},
	{"GET", "/workspaces/{id}/swarm/runs", "runs"}, {"GET", "/swarm/runs/{rid}", "run"},
	{"GET", "/swarm/swarms/{sid}/board", "board"}, {"POST", "/swarm/swarms/{sid}/board", "post-board"},
	{"GET", "/swarm/swarms/{sid}/graph", "graph"}, {"GET", "/swarm/presets", "presets"},
}

func init() {
	routes = append(routes, []route{
		{"POST", "/workspaces/{id}/swarm/swarms/{sid}/start", "start"}, {"POST", "/workspaces/{id}/swarm/swarms/{sid}/pause", "pause"}, {"POST", "/workspaces/{id}/swarm/swarms/{sid}/abort", "abort"}, {"POST", "/workspaces/{id}/swarm/swarms/{sid}/resume", "resume"},
		{"POST", "/swarm/tasks/{tid}/run", "run-task"}, {"POST", "/swarm/runs/{rid}/stop", "stop-run"},
		{"POST", "/workspaces/{id}/swarm/recruit", "recruit"}, {"POST", "/workspaces/{id}/swarm/projects/{pid}/plan", "plan"}, {"POST", "/swarm/projects/{pid}/clear", "clear-project"},
		{"DELETE", "/swarm/swarms/{sid}", "delete-swarm"}, {"DELETE", "/swarm/projects/{pid}", "delete-project"},
		{"GET", "/swarm/swarms/{sid}/utilization", "utilization"}, {"GET", "/swarm/swarms/{sid}/waiting", "waiting"}, {"POST", "/workspaces/{id}/swarm/swarms/{sid}/agent-stop", "agent-stop"},
		{"GET", "/swarm/tasks/{tid}/goals", "task-goals"}, {"POST", "/swarm/tasks/{tid}/goals", "create-task-goal"}, {"GET", "/swarm/projects/{pid}/goals", "project-goals"}, {"POST", "/swarm/projects/{pid}/goals", "create-project-goal"},
		{"PATCH", "/swarm/goals/{gid}", "update-goal"}, {"DELETE", "/swarm/goals/{gid}", "delete-goal"},
		{"GET", "/swarm/swarms/{sid}/standing-goals", "standing-goals"}, {"PUT", "/swarm/swarms/{sid}/standing-goals", "put-standing-goals"},
		{"POST", "/swarm/tasks/{tid}/verify", "verify"}, {"POST", "/swarm/tasks/{tid}/verify/stop", "stop-verify"}, {"GET", "/swarm/tasks/{tid}/verification", "verification"},
		{"GET", "/swarm/swarms/{sid}/triggers", "triggers"}, {"POST", "/swarm/swarms/{sid}/triggers", "create-trigger"}, {"PATCH", "/swarm/triggers/{tid}", "update-trigger"}, {"DELETE", "/swarm/triggers/{tid}", "delete-trigger"},
	}...)
	for i := range routes {
		routes[i].template = "/api/v1" + routes[i].template
	}
}
func match(template, path string) (map[string]string, bool) {
	a, b := strings.Split(template, "/"), strings.Split(path, "/")
	if len(a) != len(b) {
		return nil, false
	}
	p := map[string]string{}
	for i, s := range a {
		if strings.HasPrefix(s, "{") {
			if b[i] == "" {
				return nil, false
			}
			p[strings.Trim(s, "{}")] = b[i]
		} else if s != b[i] {
			return nil, false
		}
	}
	return p, true
}
func HandlesHTTP(path string) bool {
	if publicMatch(path) {
		return true
	}
	for _, rt := range routes {
		if _, ok := match(rt.template, path); ok {
			return true
		}
	}
	return false
}
func (h *Handler) Handles(r *http.Request) bool { return HandlesHTTP(r.URL.EscapedPath()) }

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func respond(w http.ResponseWriter, status int, v any) {
	raw, e := swarm.MarshalModelJSON(v)
	if e != nil {
		httpjson.Text(w, 500, "internal: response serialization failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
func problem(w http.ResponseWriter, e error) { status, p := core.AsProblem(e); respond(w, status, p) }
func (h *Handler) admit(r *http.Request, a auth.Context, template string) error {
	deny := func(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
	if a.MCPOnly {
		return deny("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	if e := h.options.Guard(r, a, template); e != nil {
		return e
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return deny("share requires email-OTP verification")
		}
		return deny("share token is scoped to a single session")
	}
	if template == "/api/v1/swarm/presets" {
		return nil
	}
	need := access.Edit
	if r.Method == "GET" {
		need = access.View
	}
	return h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Swarm, need, "requires swarm:"+need.String())
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.servePublic(w, r) {
		return
	}
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	allow := []string{}
	selected := ""
	for _, rt := range routes {
		p, ok := match(rt.template, r.URL.EscapedPath())
		if !ok {
			continue
		}
		if selected == "" {
			selected = rt.template
		}
		if selected != rt.template {
			continue
		}
		telemetryrequest.SelectedRoute(r, rt.template)
		allow = append(allow, rt.method)
		if rt.method == "GET" {
			allow = append(allow, "HEAD")
		}
		if r.Method != rt.method && !(r.Method == "HEAD" && rt.method == "GET") {
			continue
		}
		a, e := h.options.Resolve(r)
		if e != nil {
			problem(w, e)
			return
		}
		if a.EffectiveUser.ID == "" {
			problem(w, core.Error{Kind: core.Unauthorized})
			return
		}
		agent := a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPOnly || a.Scope != nil
		r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: agent, RootWithheld: agent && !agentpolicy.ReadOnlyRouteAllowed(r.Method, rt.template)}))
		if e = h.admit(r, a, rt.template); e != nil {
			problem(w, e)
			return
		}
		for _, segment := range strings.Split(rt.template, "/") {
			if !strings.HasPrefix(segment, "{") {
				continue
			}
			k := strings.Trim(segment, "{}")
			decoded, e := url.PathUnescape(p[k])
			if e != nil || !utf8.ValidString(decoded) {
				httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+k+"`")
				return
			}
			p[k] = decoded
		}
		value, status, e := h.dispatch(w, r, a, rt.operation, p)
		if e != nil {
			if !errors.Is(e, extracted) {
				problem(w, e)
			}
			return
		}
		if status == 204 {
			w.WriteHeader(status)
		} else {
			respond(w, status, value)
		}
		return
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
	} else {
		w.WriteHeader(404)
	}
}

var extracted = errors.New("extractor wrote rejection")

func decode[T any](w http.ResponseWriter, r *http.Request, schema httpjson.Schema) (T, error) {
	var out T
	fields, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return out, extracted
	}
	raw, e := json.Marshal(fields)
	if e == nil {
		e = json.Unmarshal(raw, &out)
	}
	return out, e
}
