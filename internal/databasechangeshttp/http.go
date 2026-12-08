// Package databasechangeshttp preserves the source reviewed-change HTTP surface.
package databasechangeshttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/databasechanges"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"otto/internal/state"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Store         *state.Store
	Service       *databasechanges.Service
	Resolve       func(*http.Request) (auth.Context, error)
	ReadOnlyGuard func(*http.Request, auth.Context) error
}
type Handler struct {
	options Options
	grants  *access.GrantsRepo
}

func New(o Options) (*Handler, error) {
	if o.Store == nil || o.Service == nil || !o.Service.UsesStore(o.Store) || o.Resolve == nil || o.ReadOnlyGuard == nil {
		return nil, errors.New("database changes HTTP requires actual shared store, service and authentication")
	}
	return &Handler{options: o, grants: access.NewGrantsRepo(o.Store)}, nil
}

type Route struct {
	Template string
	Methods  string
}

var Routes = []Route{{"/api/v1/database-changes", "GET,HEAD,POST"}, {"/api/v1/database-changes/{id}", "GET,HEAD,PUT"}, {"/api/v1/database-changes/{id}/executors", "GET,HEAD"}, {"/api/v1/database-changes/{id}/validate", "POST"}, {"/api/v1/database-changes/{id}/submit", "POST"}, {"/api/v1/database-changes/{id}/approve", "POST"}, {"/api/v1/database-changes/{id}/reject", "POST"}, {"/api/v1/database-changes/{id}/execute", "POST"}, {"/api/v1/database-changes/{id}/cancel", "POST"}, {"/api/v1/database-changes/{id}/reconcile", "POST"}}

func Match(path string) (Route, string, bool) {
	actual := strings.Split(path, "/")
	for _, route := range Routes {
		pattern := strings.Split(route.Template, "/")
		if len(actual) != len(pattern) {
			continue
		}
		id := ""
		matched := true
		for i, part := range pattern {
			if part == "{id}" {
				if actual[i] == "" {
					matched = false
					break
				}
				id = actual[i]
			} else if actual[i] != part {
				matched = false
				break
			}
		}
		if matched {
			return route, id, true
		}
	}
	return Route{}, "", false
}
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	data, e := orderedjson.Marshal(v)
	if e != nil {
		http.Error(w, "JSON serialization failed", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(data)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	s, p := core.AsProblem(e)
	write(w, r, s, p)
}
func reply(w http.ResponseWriter, r *http.Request, value any, e error) {
	if e != nil {
		problem(w, r, e)
	} else {
		write(w, r, 200, value)
	}
}

var targetSchema = httpjson.Schema{Name: "ChangeTarget", Fields: []httpjson.Field{{Name: "connection_id", Kind: httpjson.String, Required: true}, {Name: "node", Kind: httpjson.String, Required: true}}}
var inputSchema = httpjson.Schema{Name: "ChangeInput", Fields: []httpjson.Field{{Name: "title", Kind: httpjson.String, Required: true}, {Name: "description", Kind: httpjson.String, Default: true}, {Name: "script", Kind: httpjson.String, Required: true}, {Name: "targets", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &targetSchema}}}}
var revisionSchema = httpjson.Schema{Name: "Revision", Fields: []httpjson.Field{{Name: "revision", Kind: httpjson.Int64, Required: true}, {Name: "note", Kind: httpjson.String, Default: true}}}
var reviseSchema = httpjson.Schema{Name: "Revise", Fields: []httpjson.Field{{Name: "revision", Kind: httpjson.Int64, Required: true}}, Flatten: &inputSchema}
var validateSchema = httpjson.Schema{Name: "Validate", Fields: []httpjson.Field{{Name: "revision", Kind: httpjson.Int64, Required: true}, {Name: "executor_id", Kind: httpjson.String, Required: true}}}
var reconcileSchema = httpjson.Schema{Name: "Reconcile", Fields: []httpjson.Field{{Name: "revision", Kind: httpjson.Int64, Required: true}, {Name: "attempt_id", Kind: httpjson.String, Required: true}, {Name: "outcome", Kind: httpjson.String, Required: true}, {Name: "note", Kind: httpjson.String, Required: true}}}

func fieldsInput(fields map[string]json.RawMessage) databasechanges.Input {
	var in databasechanges.Input
	raw, _ := json.Marshal(fields)
	_ = json.Unmarshal(raw, &in)
	return in
}
func revision(fields map[string]json.RawMessage) int64 {
	var n int64
	_ = json.Unmarshal(fields["revision"], &n)
	return n
}
func text(fields map[string]json.RawMessage, key string) string {
	v := httpjson.StringField(fields, key)
	if v == nil {
		return ""
	}
	return *v
}
func form(raw string) string {
	var out strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '+' {
			out.WriteByte(' ')
		} else if raw[i] == '%' && i+2 < len(raw) {
			v, e := strconv.ParseUint(raw[i+1:i+3], 16, 8)
			if e == nil {
				out.WriteByte(byte(v))
				i += 2
			} else {
				out.WriteByte(raw[i])
			}
		} else {
			out.WriteByte(raw[i])
		}
	}
	return rustutf8.Lossy([]byte(out.String()))
}
func query(w http.ResponseWriter, r *http.Request) (*string, *string, bool) {
	values := map[string]string{}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		k, v = form(k), form(v)
		if k != "before" && k != "connection_id" {
			continue
		}
		if _, exists := values[k]; exists {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
			return nil, nil, false
		}
		values[k] = v
	}
	ptr := func(k string) *string {
		v, ok := values[k]
		if !ok {
			return nil
		}
		return &v
	}
	return ptr("before"), ptr("connection_id"), true
}

// HEAD suppresses all handler bodies, including extraction rejections emitted
// by shared httpjson helpers. The helpers retain their GET Content-Length.
type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w = headWriter{w}
	}
	route, rawID, ok := Match(r.URL.EscapedPath())
	if !ok {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	allowed := false
	for _, m := range strings.Split(route.Methods, ",") {
		allowed = allowed || m == r.Method
	}
	if !allowed {
		w.Header().Set("Allow", route.Methods)
		w.WriteHeader(405)
		return
	}
	ctx, release, e := h.options.Service.Admit(r.Context())
	if e != nil {
		problem(w, r, e)
		return
	}
	defer release()
	r = r.WithContext(ctx)
	a, e := h.options.Resolve(r)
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
	if route.Template == "/api/v1/database-changes/{id}/approve" && !caller.IsHuman(a) {
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: "an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"})
		return
	}
	if h.options.ReadOnlyGuard != nil {
		if e = h.options.ReadOnlyGuard(r, a); e != nil {
			problem(w, r, e)
			return
		}
	}
	if a.Scope != nil {
		message := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: message})
		return
	}
	if e = h.grants.CheckGlobal(ctx, a.EffectiveUser, access.Database, access.View, "requires database:view"); e != nil {
		problem(w, r, e)
		return
	}
	id, e := url.PathUnescape(rawID)
	if e != nil || !utf8.ValidString(id) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
		return
	}
	service := h.options.Service
	if route.Template == "/api/v1/database-changes" {
		if r.Method == "GET" || r.Method == "HEAD" {
			before, connection, ok := query(w, r)
			if !ok {
				return
			}
			v, e := service.List(ctx, a, before, connection)
			reply(w, r, v, e)
		} else {
			fields, ok := httpjson.Decode(w, r, inputSchema)
			if !ok {
				return
			}
			v, e := service.Create(ctx, a, fieldsInput(fields))
			reply(w, r, v, e)
		}
		return
	}
	if route.Template == "/api/v1/database-changes/{id}" {
		if r.Method == "GET" || r.Method == "HEAD" {
			v, e := service.Detail(ctx, a, id)
			reply(w, r, v, e)
		} else {
			fields, ok := httpjson.Decode(w, r, reviseSchema)
			if !ok {
				return
			}
			v, e := service.Revise(ctx, a, id, revision(fields), fieldsInput(fields))
			reply(w, r, v, e)
		}
		return
	}
	if strings.HasSuffix(route.Template, "/executors") {
		v, e := service.Executors(ctx, a, id)
		reply(w, r, v, e)
		return
	}
	schema := revisionSchema
	if strings.HasSuffix(route.Template, "/validate") {
		schema = validateSchema
	} else if strings.HasSuffix(route.Template, "/reconcile") {
		schema = reconcileSchema
	}
	fields, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return
	}
	n := revision(fields)
	var value databasechanges.Change
	switch {
	case strings.HasSuffix(route.Template, "/validate"):
		value, e = service.Validate(ctx, a, id, n, text(fields, "executor_id"))
	case strings.HasSuffix(route.Template, "/submit"):
		value, e = service.Submit(ctx, a, id, n, text(fields, "note"))
	case strings.HasSuffix(route.Template, "/approve"):
		value, e = service.Review(ctx, a, id, n, text(fields, "note"), true)
	case strings.HasSuffix(route.Template, "/reject"):
		value, e = service.Review(ctx, a, id, n, text(fields, "note"), false)
	case strings.HasSuffix(route.Template, "/execute"):
		token := r.Header.Get("Authorization")
		if len(token) >= 7 {
			token = token[7:]
		} else {
			token = ""
		}
		value, e = service.Execute(ctx, a, token, id, n)
	case strings.HasSuffix(route.Template, "/cancel"):
		value, e = service.Cancel(ctx, a, id, n)
	case strings.HasSuffix(route.Template, "/reconcile"):
		value, e = service.Reconcile(ctx, a, id, n, text(fields, "attempt_id"), text(fields, "outcome"), text(fields, "note"))
	}
	reply(w, r, value, e)
}
