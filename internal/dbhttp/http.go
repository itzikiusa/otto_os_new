package dbhttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbviewer"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/state"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Store            *state.Store
	DB               *dbviewer.Service
	Resolve          func(*http.Request) (auth.Context, error)
	Drafter          dbviewer.SQLDrafter
	Assistant        *dbviewer.Assistant
	OnConfirmedWrite func(identity.User, connectionsrepo.Connection, string)
}
type handler struct {
	o       Options
	policy  *policy
	mongosh *mongoshProbe
}

func New(o Options) (http.Handler, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.DB == nil || o.Resolve == nil {
		return nil, errors.New("database HTTP requires state, native database service and authenticated resolver")
	}
	return &handler{o: o, policy: newPolicy(o.Store, o.DB), mongosh: processMongoshProbe}, nil
}

type routeSpec struct{ template, methods string }

var routes = []routeSpec{
	{"/connections/{id}/db/explain-with-agent", "POST"},
	{"/connections/{id}/db/assist", "POST"}, {"/connections/{id}/db/assist/{aid}/summary", "POST"}, {"/connections/{id}/db/assist/{aid}", "DELETE"},
	{"/db/multi-run/plan", "POST"}, {"/db/multi-runs", "GET,HEAD,POST"}, {"/db/multi-runs/{rid}", "GET,HEAD"}, {"/db/multi-runs/{rid}/items/{index}", "GET,HEAD"}, {"/db/multi-runs/{rid}/cancel", "POST"},
	{"/connections/unsaved/db/test", "POST"},
	{"/connections/{id}/db/export", "POST"}, {"/connections/{id}/db/export-to-path", "POST"}, {"/connections/{id}/db/import", "POST"}, {"/connections/{id}/db/import-upload", "POST"},
	{"/connections/{id}/db/test", "POST"}, {"/connections/{id}/db/capabilities", "GET,HEAD"}, {"/connections/{id}/db/schema", "GET,HEAD"},
	{"/connections/{id}/db/schema/children", "POST"}, {"/connections/{id}/db/schema/counts", "POST"}, {"/connections/{id}/db/search-objects", "POST"}, {"/connections/{id}/db/object", "POST"}, {"/connections/{id}/db/schema-graph", "POST"},
	{"/connections/{id}/db/query", "POST"}, {"/connections/{id}/db/query-plan", "POST"}, {"/connections/{id}/db/mcp-query", "POST"}, {"/connections/{id}/db/cancel", "POST"},
	{"/connections/{id}/db/close", "POST"}, {"/connections/{id}/db/query-status", "POST"}, {"/connections/{id}/db/completion", "POST"}, {"/connections/{id}/db/completion/refresh", "POST"},
	{"/connections/{id}/db/nl-to-sql", "POST"}, {"/connections/{id}/db/history", "GET,HEAD"}, {"/connections/{id}/db/history/{entry}", "GET,HEAD"}, {"/db/history", "GET,HEAD"},
	{"/workspaces/{wid}/db/saved-queries", "GET,HEAD,POST"}, {"/db/saved-queries/{qid}", "PATCH,DELETE"},
	{"/workspaces/{wid}/db/dashboards", "GET,HEAD,POST"}, {"/db/dashboards/{id}", "GET,HEAD,PATCH,DELETE"},
	{"/workspaces/{wid}/db/widgets", "GET,HEAD,POST"}, {"/db/widgets/{id}", "PATCH,DELETE"}, {"/db/widgets/{id}/run", "POST"},
	{"/db/mongosh", "GET,HEAD"},
}

func matchRoute(path string) (routeSpec, map[string]string, bool) {
	path, ok := strings.CutPrefix(path, "/api/v1")
	if !ok {
		return routeSpec{}, nil, false
	}
	actual := strings.Split(path, "/")
	for _, route := range routes {
		pattern := strings.Split(route.template, "/")
		if len(pattern) != len(actual) {
			continue
		}
		values := map[string]string{}
		matched := true
		for i, part := range pattern {
			if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
				if actual[i] == "" {
					matched = false
					break
				}
				value, e := url.PathUnescape(actual[i])
				if e != nil {
					matched = false
					break
				}
				values[part[1:len(part)-1]] = value
			} else if part != actual[i] {
				matched = false
				break
			}
		}
		if matched {
			return route, values, true
		}
	}
	return routeSpec{}, nil, false
}
func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if e := encoder.Encode(value); e != nil {
		http.Error(w, "JSON serialization failed", 500)
		return
	}
	data := bytes.TrimSuffix(out.Bytes(), []byte{'\n'})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(data)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, value := core.AsProblem(e)
	writeJSON(w, r, status, value)
}
func reply(w http.ResponseWriter, r *http.Request, value any, e error) {
	if e != nil {
		problem(w, r, e)
	} else {
		writeJSON(w, r, 200, value)
	}
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	route, values, matched := matchRoute(r.URL.EscapedPath())
	if !matched {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	allowed := false
	for _, method := range strings.Split(route.methods, ",") {
		allowed = allowed || r.Method == method
	}
	if !allowed {
		w.Header().Set("Allow", route.methods)
		w.WriteHeader(405)
		return
	}
	actor, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if actor.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if actor.MCPOnly {
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"})
		return
	}
	if actor.Scope != nil {
		detail := "share token is scoped to a single session"
		if actor.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: detail})
		return
	}
	need := featureNeed(route.template, r.Method)
	if !actor.EffectiveUser.IsRoot && strings.HasPrefix(route.template, "/connections/{id}/db/") {
		enforced, err := h.o.DB.IsEnforced(r.Context(), values["id"])
		if err != nil {
			problem(w, r, err)
			return
		}
		if enforced {
			need = access.View
		}
	}
	if e = h.policy.grants.CheckGlobal(r.Context(), actor.EffectiveUser, access.Database, need, "Database feature access required"); e != nil {
		problem(w, r, e)
		return
	}
	// Path extraction follows authenticated middleware and feature admission,
	// before body/handler extraction, as in source Axum Path<String>.
	for _, segment := range strings.Split(route.template, "/") {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			key := segment[1 : len(segment)-1]
			if !utf8.ValidString(values[key]) {
				message := "Invalid URL: Invalid UTF-8 in `" + key + "`"
				if r.Method == "HEAD" {
					w.Header().Set("Content-Type", "text/plain; charset=utf-8")
					w.Header().Set("Content-Length", strconv.Itoa(len(message)))
					w.WriteHeader(400)
				} else {
					httpjson.Text(w, 400, message)
				}
				return
			}
		}
	}
	if route.template == "/db/mongosh" {
		writeJSON(w, r, 200, h.mongosh.get(r.Context()))
		return
	}
	if route.template == "/db/history" {
		h.allHistory(w, r, actor.EffectiveUser)
		return
	}
	if strings.Contains(route.template, "/db/assist") || route.template == "/connections/{id}/db/explain-with-agent" {
		h.assist(w, r, route, values, actor.EffectiveUser)
		return
	}
	if strings.HasPrefix(route.template, "/db/multi-run") {
		h.multiRun(w, r, route, values, actor.EffectiveUser)
		return
	}
	if strings.HasPrefix(route.template, "/connections/") {
		h.connection(w, r, route, values, actor.EffectiveUser)
		return
	}
	h.persistence(w, r, route, values, actor.EffectiveUser)
}

func featureNeed(template, method string) access.Capability {
	if method == "GET" || method == "HEAD" {
		return access.View
	}
	if template == "/connections/unsaved/db/test" {
		return access.Edit
	}
	switch template {
	case "/connections/{id}/db/test", "/connections/{id}/db/schema/children", "/connections/{id}/db/schema/counts", "/connections/{id}/db/search-objects", "/connections/{id}/db/object", "/connections/{id}/db/schema-graph", "/connections/{id}/db/query-plan":
		return access.View
	}
	return access.Edit
}
