// Package assistanthttp preserves the personal Assistant REST boundary over the
// shared concrete runtime. It borrows all services and starts no workers.
package assistanthttp

import (
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/assistant"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/telemetryrequest"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Runtime *assistant.Runtime
	Resolve func(*http.Request) (auth.Context, error)
	Policy  *Policy
}
type Handler struct{ o Options }
type Policy struct {
	runtime *assistant.Runtime
	grants  *access.GrantsRepo
}

func NewPolicy(r *assistant.Runtime) *Policy {
	if r == nil {
		return nil
	}
	return &Policy{r, access.NewGrantsRepo(r.Store())}
}
func New(o Options) (*Handler, error) {
	if o.Runtime == nil || o.Resolve == nil || o.Policy == nil || o.Policy.runtime != o.Runtime || o.Runtime.AgentPolicy() == nil {
		return nil, errors.New("assistant HTTP requires the actual shared runtime, policy and authentication")
	}
	return &Handler{o}, nil
}
func (p *Policy) admit(r *http.Request, a auth.Context, template string) error {
	deny := func(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
	if a.MCPOnly {
		return deny("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	sid := a.ManagedSessionID
	if sid == nil {
		sid = a.MCPSessionID
	}
	if sid != nil && !agentpolicy.ReadOnlyRouteAllowed(r.Method, template) {
		v := p.runtime.AgentPolicy().SessionReadOnly(r.Context(), *sid)
		if v == nil || *v {
			return deny("this agent session is read-only: it may read but not change anything")
		}
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return deny("share requires email-OTP verification")
		}
		return deny("share token is scoped to a single session")
	}
	need := access.Edit
	if r.Method == "GET" || template == "/api/v1/assistant/route/preview" {
		need = access.View
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
}

type route struct{ method, template, operation string }

var routes = func() []route {
	out := []route{
		{"GET", "/assistant/threads", "threads"}, {"POST", "/assistant/threads", "create-thread"},
		{"GET", "/assistant/threads/{id}", "thread"}, {"PATCH", "/assistant/threads/{id}", "update-thread"}, {"DELETE", "/assistant/threads/{id}", "delete-thread"},
		{"GET", "/assistant/threads/{id}/turns", "turns"}, {"POST", "/assistant/threads/{id}/turns", "send"},
		{"POST", "/assistant/threads/{id}/attachments", "attachment"}, {"POST", "/assistant/threads/{id}/route", "route"}, {"POST", "/assistant/threads/{id}/delegate", "delegate"},
		{"POST", "/assistant/route/preview", "preview"}, {"GET", "/assistant/needs-you", "needs"},
		{"GET", "/assistant/tasks", "tasks"}, {"POST", "/assistant/tasks", "create-task"}, {"GET", "/assistant/tasks/{id}", "task"}, {"POST", "/assistant/tasks/{id}/{action}", "action"},
		{"GET", "/assistant/memory", "memory"}, {"PUT", "/assistant/memory", "profile"}, {"POST", "/assistant/memory", "add-memory"},
		{"POST", "/assistant/memory/undo", "undo"}, {"GET", "/assistant/memory/import/hermes", "hermes-preview"}, {"POST", "/assistant/memory/import/hermes", "hermes-import"},
		{"DELETE", "/assistant/memory/{id}", "delete-memory"}, {"POST", "/assistant/memory/{id}/accept", "accept"}, {"POST", "/assistant/forget", "forget"},
		{"GET", "/assistant/routing", "routing"}, {"PUT", "/assistant/routing", "put-routing"}, {"GET", "/assistant/limits", "limits"}, {"POST", "/assistant/agent/{tool}", "tool"},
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
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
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
			v, e := url.PathUnescape(p[key])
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
	w.WriteHeader(404)
}
