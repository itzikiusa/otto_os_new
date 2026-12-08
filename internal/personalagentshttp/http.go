// Package personalagentshttp adapts the source Personal Agents and agent rooms
// REST routes over borrowed concrete runtime/state authorities.
package personalagentshttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
	"otto/internal/personalagents"
	"otto/internal/personalagentsrepo"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Agents                *personalagentsrepo.Repo
	Rooms                 *personalagentsrepo.RoomsRepo
	Engine                *personalagents.Engine
	Manager               *sessionmanager.Manager
	AgentPolicy           *agentpolicy.Service
	Events                *events.Bus
	DataDir, Home, BootID string
	Resolve               func(*http.Request) (auth.Context, error)
	Policy                *Policy
}
type Handler struct {
	o         Options
	store     *state.Store
	approvals *mcprepo.Approvals
}

func New(o Options) (*Handler, error) {
	if o.Agents == nil || o.Rooms == nil || o.Engine == nil || o.Manager == nil || o.AgentPolicy == nil || o.Events == nil || o.Resolve == nil || o.Policy == nil || o.DataDir == "" || o.Home == "" || o.BootID == "" {
		return nil, errors.New("personal agents HTTP requires actual shared repositories, engine, manager, policy, events, captured paths/boot identity and authentication")
	}
	s := o.Agents.Store()
	if s == nil || s.Reader == nil || s.Writer == nil || o.Rooms.Store() != s || o.Policy.store != s || o.Policy.agents != o.AgentPolicy || !o.Engine.DependenciesMatch(s, o.Manager, o.AgentPolicy, o.Events) {
		return nil, errors.New("personal agents HTTP authorities must share the selected store/runtime")
	}
	return &Handler{o: o, store: s, approvals: mcprepo.NewApprovals(s)}, nil
}

type Policy struct {
	store  *state.Store
	agents *agentpolicy.Service
	roles  *access.RoleChecker
	grants *access.GrantsRepo
}

func NewPolicy(s *state.Store, a *agentpolicy.Service) *Policy {
	if s == nil || a == nil {
		return nil
	}
	return &Policy{s, a, access.NewRoleChecker(s), access.NewGrantsRepo(s)}
}
func (p *Policy) admit(r *http.Request, a auth.Context, template string) error {
	if a.MCPOnly {
		return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	sid := a.ManagedSessionID
	if sid == nil {
		sid = a.MCPSessionID
	}
	if sid != nil && !agentpolicy.ReadOnlyRouteAllowed(r.Method, template) {
		v := p.agents.SessionReadOnly(r.Context(), *sid)
		if v == nil || *v {
			return forbidden("this agent session is read-only: it may read but not change anything")
		}
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return forbidden("share requires email-OTP verification")
		}
		return forbidden("share token is scoped to a single session")
	}
	need := access.Edit
	if r.Method == "GET" || template == "/api/v1/personal-agents/{id}/runs" || template == "/api/v1/personal-agents/runs/{run_id}/report" {
		need = access.View
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.ScheduledTasks, need, "requires scheduled_tasks:"+need.String())
}

type route struct{ method, template, operation string }

var routes = func() []route {
	out := []route{
		{"GET", "/workspaces/{id}/personal-agents", "list"}, {"POST", "/workspaces/{id}/personal-agents", "create"},
		{"GET", "/personal-agents/{id}", "get"}, {"PATCH", "/personal-agents/{id}", "update"}, {"DELETE", "/personal-agents/{id}", "remove"},
		{"GET", "/personal-agents/{id}/schedules", "list-schedules"}, {"POST", "/personal-agents/{id}/schedules", "create-schedule"},
		{"PATCH", "/personal-agents/schedules/{schedule_id}", "update-schedule"}, {"DELETE", "/personal-agents/schedules/{schedule_id}", "delete-schedule"},
		{"GET", "/personal-agents/{id}/memory", "read-memory"}, {"PUT", "/personal-agents/{id}/memory", "save-memory"},
		{"GET", "/personal-agents/{id}/context", "read-context"}, {"PUT", "/personal-agents/{id}/context", "save-context"},
		{"POST", "/personal-agents/{id}/run", "run"}, {"GET", "/personal-agents/{id}/runs", "runs"},
		{"GET", "/personal-agents/runs/{run_id}/report", "report"}, {"POST", "/personal-agents/runs/{run_id}/cancel", "cancel"},
		{"POST", "/personal-agents/{id}/chat-session", "chat"},
		{"GET", "/personal-agents/{id}/routines", "routines"}, {"PUT", "/personal-agents/{id}/personality", "set-personality"},
		{"GET", "/workspaces/{id}/agent-rooms", "rooms"}, {"POST", "/workspaces/{id}/agent-rooms", "create-room"},
		{"GET", "/agent-rooms/{id}", "room"}, {"PATCH", "/agent-rooms/{id}", "update-room"}, {"DELETE", "/agent-rooms/{id}", "delete-room"},
		{"POST", "/agent-rooms/{id}/members", "add-member"}, {"DELETE", "/agent-rooms/{id}/members/{agent_id}", "remove-member"},
		{"GET", "/agent-rooms/{id}/messages", "messages"}, {"POST", "/agent-rooms/{id}/messages", "post-message"},
		{"GET", "/personal-agents/{id}/autonomy", "autonomy"}, {"PUT", "/personal-agents/{id}/autonomy", "save-autonomy"},
		{"POST", "/personal-agents/{id}/goals/{goal_id}/run", "goal-run"}, {"GET", "/personal-agents/{id}/activity", "activity"},
		{"GET", "/personal-agents/{id}/memories", "memories"}, {"POST", "/personal-agents/{id}/memories/edit", "edit-memory"}, {"POST", "/personal-agents/{id}/reset", "reset"},
	}
	for i := range out {
		out[i].template = "/api/v1" + out[i].template
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := strings.Split(out[i].template, "/"), strings.Split(out[j].template, "/")
		for k := 0; k < len(a) && k < len(b); k++ {
			x, y := strings.HasPrefix(a[k], "{"), strings.HasPrefix(b[k], "{")
			if x != y {
				return !x
			}
		}
		return false
	})
	return out
}()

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
func respond(w http.ResponseWriter, status int, v any) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		httpjson.Text(w, 500, "internal: response serialization failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
func problem(w http.ResponseWriter, e error) { code, p := core.AsProblem(e); respond(w, code, p) }
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	selected := ""
	allow := []string{}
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
		a, e := h.o.Resolve(r)
		if e != nil {
			problem(w, e)
			return
		}
		if a.EffectiveUser.ID == "" {
			problem(w, core.Error{Kind: core.Unauthorized})
			return
		}
		human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
		write := r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"
		r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && write}))
		if e = h.o.Policy.admit(r, a, rt.template); e != nil {
			problem(w, e)
			return
		}
		for _, segment := range strings.Split(rt.template, "/") {
			if !strings.HasPrefix(segment, "{") {
				continue
			}
			key := strings.Trim(segment, "{}")
			raw := p[key]
			v, e := url.PathUnescape(raw)
			if e != nil || !utf8.ValidString(v) {
				httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
				return
			}
			p[key] = v
		}
		h.dispatch(w, r, a, rt.operation, p)
		return
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	http.NotFound(w, r)
}
func optionalRaw(m map[string]json.RawMessage, key string) *json.RawMessage {
	v, ok := m[key]
	if !ok || string(v) == "null" {
		return nil
	}
	return &v
}
