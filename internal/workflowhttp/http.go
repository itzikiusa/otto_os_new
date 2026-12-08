// Package workflowhttp exposes the exact implemented workflow routes over the
// actual persisted service. Node kinds require their concrete service hosts;
// unavailable or unimplemented kinds fail explicitly.
package workflowhttp

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"otto/internal/telemetryrequest"
	"otto/internal/transcript"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Options struct {
	Generation workflows.GenerationAgent
	Store      *workflows.Store
	Triggers   *workflows.TriggersStore
	Progress   *workflows.ProgressStore
	Service    *workflows.Service
	Workspaces  *workspaces.Repo
	RepoLocator RepoLocator
	// Home is a trusted captured host override, never a request field. Nil keeps process HOME.
	Home    *string
	DataDir string
	Events  *events.Bus
	Resolve func(*http.Request) (auth.Context, error)
	Policy  Policy
	Now     func() time.Time
}
type route struct {
	method, path string
	public       bool
	run          func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)
}
type Handler struct {
	o        Options
	routes   []route
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
}

func nilValue(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func:
		return r.IsNil()
	}
	return false
}
func New(o Options) (*Handler, error) {
	if o.Service == nil || !o.Service.HTTPHostMatches(o.Store, o.Triggers, o.Progress) || o.Workspaces == nil || nilValue(o.RepoLocator) || o.Events == nil || o.Resolve == nil || nilValue(o.Policy) || o.DataDir == "" {
		return nil, errors.New("workflow HTTP requires actual matching stores/service, workspaces, Git store, events, data directory, authentication and policy")
	}
	if o.Home != nil {
		home := *o.Home
		o.Home = &home
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	h := &Handler{o: o}
	h.register()
	return h, nil
}
func (h *Handler) Close() { h.mu.Lock(); h.closed = true; h.mu.Unlock(); h.requests.Wait() }
func (h *Handler) add(method, path string, run func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)) {
	h.routes = append(h.routes, route{method, "/api/v1" + path, false, run})
}
func match(pattern, path string) (map[string]string, bool) {
	w, a := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(w) != len(a) {
		return nil, false
	}
	out := map[string]string{}
	for i, v := range w {
		if strings.HasPrefix(v, "{") {
			if a[i] == "" {
				return nil, false
			}
			s, e := url.PathUnescape(a[i])
			if e != nil {
				return nil, false
			}
			out[v[1:len(v)-1]] = s
		} else if v != a[i] {
			return nil, false
		}
	}
	return out, true
}
func (h *Handler) selected(path string) string {
	best, score := "", -1
	for _, r := range h.routes {
		if _, ok := match(r.path, path); ok {
			s := 0
			for _, v := range strings.Split(r.path, "/") {
				if !strings.HasPrefix(v, "{") {
					s++
				}
			}
			if s > score {
				best, score = r.path, s
			}
		}
	}
	return best
}
func (h *Handler) Handles(r *http.Request) bool { return h.selected(r.URL.EscapedPath()) != "" }

type headResponse struct{ http.ResponseWriter }

func (w headResponse) Write(b []byte) (int, error) { return len(b), nil }
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		problem(w, r, core.Error{Kind: core.Upstream, Detail: "workflow service is shutting down"})
		return
	}
	h.requests.Add(1)
	h.mu.Unlock()
	defer h.requests.Done()
	selected := h.selected(r.URL.EscapedPath())
	telemetryrequest.SelectedRoute(r, selected)
	a := auth.Context{}
	if selected != "" {
		public := false
		for _, route := range h.routes {
			if route.path == selected {
				public = route.public
				break
			}
		}
		if !public {
			var e error
			a, e = h.o.Resolve(r)
			if e != nil {
				problem(w, r, e)
				return
			}
			if a.EffectiveUser.ID == "" {
				problem(w, r, core.Error{Kind: core.Unauthorized})
				return
			}
			params, _ := match(selected, r.URL.EscapedPath())
			if params["wid"] == "scratch" {
				w.WriteHeader(404)
				return
			}
			if e = h.o.Policy.Authorize(r, a, selected); e != nil {
				problem(w, r, e)
				return
			}
		}
	}
	allow := []string{}
	for _, route := range h.routes {
		if route.path != selected {
			continue
		}
		p, ok := match(route.path, r.URL.EscapedPath())
		if !ok {
			continue
		}
		allow = append(allow, route.method)
		if r.Method != route.method && !(r.Method == "HEAD" && route.method == "GET") {
			continue
		}
		for key, value := range p {
			if !utf8.ValidString(value) {
				httpjson.Text(w, 400, "Invalid UTF-8 in `"+key+"`")
				return
			}
		}
		route.run(w, r, a, p)
		return
	}
	if len(allow) > 0 {
		for _, m := range allow {
			if m == "GET" {
				allow = append(allow, "HEAD")
				break
			}
		}
		sort.Strings(allow)
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
}
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	b, e := json.Marshal(v)
	if e != nil {
		status = 500
		b = []byte(`{"code":"internal","message":"internal: JSON encoding failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, v := core.AsProblem(e)
	write(w, r, status, v)
}
func invalid(s string) error                         { return core.Error{Kind: core.Invalid, Detail: s} }
func notfound(s string) error                        { return core.Error{Kind: core.NotFound, Detail: s} }
func decodeValue(raw json.RawMessage, out any) error { return json.Unmarshal(raw, out) }
func body[T any](w http.ResponseWriter, r *http.Request, parse func([]byte) (T, *serdejson.Error), optional bool) (T, bool) {
	var zero T
	m, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	isjson := e == nil && (m == "application/json" || strings.HasPrefix(m, "application/") && strings.HasSuffix(m, "+json"))
	if !isjson {
		if optional {
			return zero, true
		}
		httpjson.Text(w, 415, "Expected request with `Content-Type: application/json`")
		return zero, false
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, httpjson.DefaultBodyLimit+1))
	if e != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+e.Error())
		return zero, false
	}
	if len(raw) > httpjson.DefaultBodyLimit {
		httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return zero, false
	}
	out, pe := parse(raw)
	if pe != nil {
		code, prefix := 400, "Failed to parse the request body as JSON: "
		if pe.Category == serdejson.Data {
			code, prefix = 422, "Failed to deserialize the JSON body into the target type: "
		}
		httpjson.Text(w, code, prefix+pe.Error())
		return zero, false
	}
	return out, true
}

// Query uses source form_urlencoded's tolerant percent decoding and visits
// known fields in arrival order before returning the typed lookup map.
func query(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	kinds := map[string]string{}
	path := r.URL.Path
	switch {
	case strings.HasSuffix(path, "/versions"):
		kinds = map[string]string{"summary": "bool", "limit": "int", "before_version": "int"}
	case strings.HasSuffix(path, "/runs"):
		kinds["summary"] = "bool"
	case strings.HasSuffix(path, "/progress"):
		kinds["after_rev"] = "int"
	case strings.HasSuffix(path, "/checkpoints"):
		kinds = map[string]string{"cursor": "string", "limit": "uint"}
	case strings.HasSuffix(path, "/context/read") || strings.HasSuffix(path, "/context/browse"):
		kinds["path"] = "string"
	}
	q := url.Values{}
	for _, part := range strings.Split(r.URL.RawQuery, "&") {
		if part == "" {
			continue
		}
		key, value, _ := strings.Cut(part, "=")
		key, value = formDecode(key), formDecode(value)
		kind, known := kinds[key]
		if !known {
			continue
		}
		if _, seen := q[key]; seen {
			httpQueryError(w, "duplicate field `"+key+"`")
			return nil, false
		}
		if kind == "bool" && value != "true" && value != "false" {
			httpQueryError(w, key+": provided string was not `true` or `false`")
			return nil, false
		}
		if kind == "int" || kind == "uint" {
			if e := integerError(value, kind == "uint"); e != "" {
				httpQueryError(w, key+": "+e)
				return nil, false
			}
		}
		q[key] = []string{value}
	}
	return q, true
}
func formDecode(s string) string {
	raw := []byte(strings.ReplaceAll(s, "+", " "))
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '%' && i+2 < len(raw) {
			if v, e := strconv.ParseUint(string(raw[i+1:i+3]), 16, 8); e == nil {
				out = append(out, byte(v))
				i += 2
				continue
			}
		}
		out = append(out, raw[i])
	}
	return transcript.LossyUTF8(out)
}
func integerError(s string, unsigned bool) string {
	var e error
	if unsigned {
		_, e = strconv.ParseUint(strings.TrimPrefix(s, "+"), 10, 64)
	} else {
		_, e = strconv.ParseInt(s, 10, 64)
	}
	if e == nil {
		return ""
	}
	if s == "" {
		return "cannot parse integer from empty string"
	}
	if strings.Contains(e.Error(), "value out of range") {
		if !unsigned && strings.HasPrefix(s, "-") {
			return "number too small to fit in target type"
		}
		return "number too large to fit in target type"
	}
	return "invalid digit found in string"
}
func qint(w http.ResponseWriter, q url.Values, k string, def int64) (*int64, bool) {
	v, ok := q[k]
	if !ok {
		return nil, true
	}
	if len(v) != 1 {
		httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
		return nil, false
	}
	n, e := strconv.ParseInt(v[0], 10, 64)
	if e != nil {
		httpQueryError(w, k+": "+integerError(v[0], false))
		return nil, false
	}
	return &n, true
}
func qbool(w http.ResponseWriter, q url.Values, k string) (bool, bool) {
	v, ok := q[k]
	if !ok {
		return false, true
	}
	if len(v) != 1 {
		httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
		return false, false
	}
	if v[0] != "true" && v[0] != "false" {
		httpjson.Text(w, 400, "Failed to deserialize query string: "+k+": provided string was not `true` or `false`")
		return false, false
	}
	return v[0] == "true", true
}
func pointer[T any](v T) *T { return &v }
func (h *Handler) workflow(w http.ResponseWriter, r *http.Request, a auth.Context, id string, role auth.Role) (workflows.Workflow, bool) {
	wf, e := h.o.Store.Get(r.Context(), id)
	if e == nil {
		e = h.o.Policy.Workspace(r.Context(), a, wf.WorkspaceID, role)
	}
	if e != nil {
		problem(w, r, e)
		return wf, false
	}
	return wf, true
}
func (h *Handler) run(w http.ResponseWriter, r *http.Request, a auth.Context, id string, role auth.Role) (workflows.WorkflowRun, bool) {
	v, e := h.o.Store.GetRun(r.Context(), id)
	if e == nil {
		e = h.o.Policy.Workspace(r.Context(), a, v.WorkspaceID, role)
	}
	if e != nil {
		problem(w, r, e)
		return v, false
	}
	return v, true
}
func result(w http.ResponseWriter, r *http.Request, v any, e error) {
	if e != nil {
		problem(w, r, e)
	} else {
		write(w, r, 200, v)
	}
}
func zeroString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
