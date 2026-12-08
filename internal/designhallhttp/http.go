// Package designhallhttp binds concrete Design Hall storage and publication to
// the source HTTP contract. It borrows its service and owns no background work.
package designhallhttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/httpjson"
	"otto/internal/telemetryrequest"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

type ContentValidator interface{ ValidateContent(string, []byte) error }

// ProductionValidator is the source host's complete scene3d validator. Other
// formats retain their concrete service validators and source cheap checks.
type ProductionValidator struct{}

func (ProductionValidator) ValidateContent(format string, b []byte) error {
	return designhall.ValidateHostContent(format, b)
}

type Options struct {
	Service   *designhall.Service
	Resolve   func(*http.Request) (auth.Context, error)
	Policy    *Policy
	Validator ContentValidator
}
type Handler struct{ o Options }
type route struct {
	path    string
	methods string
}

var routes = []route{
	{"/design/projects", "GET POST"}, {"/design/projects/{id}", "GET PATCH DELETE"},
	{"/design/artifacts", "GET POST"}, {"/design/artifacts/{id}", "GET PATCH DELETE"},
	{"/design/artifacts/{id}/content", "GET PUT"}, {"/design/artifacts/{id}/thumbnail", "GET PUT"},
	{"/design/artifacts/{id}/versions", "GET POST"}, {"/design/artifacts/{id}/versions/{v}/content", "GET"},
	{"/design/artifacts/{id}/versions/{v}/restore", "POST"}, {"/design/artifacts/{id}/approve", "POST"},
	{"/design/artifacts/{id}/links", "GET POST"}, {"/design/artifacts/{id}/links/{link_id}", "DELETE"},
	{"/design/links", "GET"}, {"/design/search", "GET"}, {"/design/signals", "GET POST"},
	{"/design/artifacts/{id}/brand/export", "GET"}, {"/design/artifacts/{id}/brand/impact", "POST"}, {"/design/admin/import", "POST"},
	{"/design/admin/prune", "POST"}, {"/design/admin/storage", "GET"}, {"/design/admin/auto-tidy", "PUT"},
}

func New(o Options) (*Handler, error) {
	if o.Service == nil || o.Service.Store() == nil || o.Service.Store().Pool() == nil || o.Resolve == nil || o.Policy == nil || o.Policy.guard == nil || o.Policy.store != o.Service.Store().Pool() || o.Validator == nil {
		return nil, errors.New("design HTTP requires actual shared service, authentication, policy and content validator")
	}
	v := reflect.ValueOf(o.Validator)
	if (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface || v.Kind() == reflect.Func || v.Kind() == reflect.Map || v.Kind() == reflect.Slice) && v.IsNil() {
		return nil, errors.New("design content validator is nil")
	}
	return &Handler{o}, nil
}
func match(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split("/api/v1"+pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	p := map[string]string{}
	for i, s := range want {
		if strings.HasPrefix(s, "{") {
			if got[i] == "" {
				return nil, false
			}
			v, e := url.PathUnescape(got[i])
			if e != nil {
				return nil, false
			}
			k := strings.Trim(s, "{}")
			p[k] = v
			if !utf8.ValidString(v) && p["_path_error"] == "" {
				p["_path_error"] = "Invalid URL: Invalid UTF-8 in `" + k + "`"
			}
		} else if s != got[i] {
			return nil, false
		}
	}
	return p, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, rt := range routes {
		if _, ok := match(rt.path, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	for _, rt := range routes {
		p, ok := match(rt.path, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, "/api/v1"+rt.path)
		allowed := []string{}
		accepted := false
		for _, m := range strings.Fields(rt.methods) {
			allowed = append(allowed, m)
			if m == "GET" {
				allowed = append(allowed, "HEAD")
			}
			if r.Method == m || r.Method == "HEAD" && m == "GET" {
				accepted = true
			}
		}
		if !accepted {
			// Source Router::layer authenticates and feature-checks these new family
			// method fallbacks before405, without reading path values or request bodies.
			if brandOrImportRoute(rt.path) {
				a, e := h.o.Resolve(r)
				if e != nil {
					problem(w, e)
					return
				}
				if a.EffectiveUser.ID == "" {
					problem(w, core.Error{Kind: core.Unauthorized})
					return
				}
				if e = h.o.Policy.admit(r, a, rt.path); e != nil {
					problem(w, e)
					return
				}
			}
			w.Header().Set("Allow", strings.Join(allowed, ","))
			w.WriteHeader(405)
			return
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
		if e = h.o.Policy.admit(r, a, rt.path); e != nil {
			problem(w, e)
			return
		}
		if msg := p["_path_error"]; msg != "" {
			httpjson.Text(w, 400, msg)
			return
		}
		h.dispatch(w, r, a, rt.path, p)
		return
	}
	http.NotFound(w, r)
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func respond(w http.ResponseWriter, status int, v any) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if e := encoder.Encode(v); e != nil {
		http.Error(w, "Internal Server Error", 500)
		return
	}
	body := bytes.TrimSuffix(b.Bytes(), []byte{'\n'})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
func problem(w http.ResponseWriter, e error) { s, p := core.AsProblem(e); respond(w, s, p) }
func invalid(s string) error                 { return core.Error{Kind: core.Invalid, Detail: s} }
func forbidden(s string) error               { return core.Error{Kind: core.Forbidden, Detail: s} }
func notFound(s string) error                { return core.Error{Kind: core.NotFound, Detail: s} }
func readMethod(r *http.Request) bool        { return r.Method == "GET" || r.Method == "HEAD" }
