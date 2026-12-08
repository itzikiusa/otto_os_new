package bundledskillshttp

import (
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/bundledskills"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/sourceform"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Service *bundledskills.Service
	Resolve func(*http.Request) (auth.Context, error)
	Policy  *Policy
}
type Handler struct{ o Options }

func New(o Options) (*Handler, error) {
	if o.Service == nil || o.Service.Library() == nil || o.Resolve == nil || o.Policy == nil || o.Policy.grants == nil || o.Policy.guard == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "bundledskillshttp: actual shared library service, authentication and policy required"}
	}
	return &Handler{o}, nil
}

type route struct {
	template, name, kind, allow string
	allowed                     bool
}

func lookup(r *http.Request) route {
	p := r.URL.EscapedPath()
	base := "/api/v1/library/bundled"
	read := r.Method == "GET" || r.Method == "HEAD"
	if p == base {
		return route{template: base, kind: "list", allow: "GET,HEAD", allowed: read}
	}
	tail, ok := strings.CutPrefix(p, base+"/")
	if !ok {
		return route{}
	}
	parts := strings.Split(tail, "/")
	if len(parts) == 1 && parts[0] == "install-all" {
		return route{template: base + "/install-all", kind: "bulk", allow: "POST", allowed: r.Method == "POST"}
	}
	if len(parts) == 1 && parts[0] != "" {
		return route{base + "/{name}", parts[0], "get", "GET,HEAD", read}
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "install" {
		return route{base + "/{name}/install", parts[0], "install", "POST", r.Method == "POST"}
	}
	return route{}
}
func (h *Handler) Handles(r *http.Request) bool { return lookup(r).template != "" }

type headResponse struct{ http.ResponseWriter }

func (w headResponse) Write(b []byte) (int, error) { return len(b), nil }
func (w headResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	rt := lookup(r)
	if rt.template == "" {
		w.WriteHeader(404)
		return
	}
	telemetryrequest.SelectedRoute(r, rt.template)
	if !rt.allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = h.o.Policy.authorize(r, a, rt.template); e != nil {
		problem(w, r, e)
		return
	}
	if rt.name != "" {
		rt.name, e = url.PathUnescape(rt.name)
		if e != nil || !utf8.ValidString(rt.name) {
			httpjson.Text(w, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
			return
		}
	}
	if rt.kind == "list" {
		write(w, r, 200, h.o.Service.List())
		return
	}
	if rt.kind == "get" {
		v, e := h.o.Service.Get(rt.name)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, v)
		return
	}
	q, ok := parseQuery(w, r, rt.kind == "bulk")
	if !ok {
		return
	}
	if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
		if a.EffectiveUser.IsRoot {
			problem(w, r, auth.RootRefusal(r.Context()))
		} else {
			problem(w, r, core.Error{Kind: core.Forbidden, Detail: "installing skills requires root"})
		}
		return
	}
	if rt.kind == "bulk" {
		write(w, r, 200, h.o.Service.InstallAll(q.category, q.backup, q.force))
		return
	}
	v, e := h.o.Service.Install(rt.name, q.backup)
	if e != nil {
		problem(w, r, e)
		return
	}
	if !v.Installed {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "bundled skill '" + v.Name + "'"})
		return
	}
	write(w, r, 200, v)
}

type query struct {
	category      *string
	backup, force bool
}

func parseQuery(w http.ResponseWriter, r *http.Request, bulk bool) (query, bool) {
	q := query{backup: true}
	seen := map[string]bool{}
	for _, pair := range sourceform.Pairs(r.URL.RawQuery) {
		k, v := pair.Key, pair.Value
		if k != "backup" && (!bulk || (k != "category" && k != "force")) {
			continue
		}
		if seen[k] {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
			return q, false
		}
		seen[k] = true
		if k == "category" {
			value := v
			q.category = &value
			continue
		}
		if v != "true" && v != "false" {
			httpjson.Text(w, 400, "Failed to deserialize query string: "+k+": provided string was not `true` or `false`")
			return q, false
		}
		if k == "backup" {
			q.backup = v == "true"
		} else {
			q.force = v == "true"
		}
	}
	return q, true
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	b, e := orderedjson.Marshal(v)
	if e != nil {
		httpjson.Text(w, 500, "internal: response serialization failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
