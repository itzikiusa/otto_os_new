package usagehttp

import (
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/telemetryrequest"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"otto/internal/workspaces"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Options struct {
	Engine     *usage.Engine
	Settings   *settings.SettingsRepo
	Sessions   *sessionsrepo.Repo
	Workspaces *workspaces.Repo
	Manager    *sessionmanager.Manager
	Budgets    *budget.Service
	Resolve    func(*http.Request) (auth.Context, error)
	Policy     Policy
}
type handler struct {
	o          Options
	mu         sync.Mutex
	labels     []sessionsrepo.UsageLabelRow
	labelsAt   time.Time
	totals     []usage.SessionTotals
	totalsAt   time.Time
	totalsDays uint32
}

func New(o Options) (http.Handler, error) {
	if o.Engine == nil || o.Settings == nil || o.Sessions == nil || o.Workspaces == nil || o.Manager == nil || o.Budgets == nil || o.Resolve == nil || o.Policy == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "usage HTTP requires engine, repositories, manager, budgets, resolver and policy"}
	}
	return &handler{o: o}, nil
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, e := responseJSON(v)
	if e != nil {
		http.Error(w, "serialize usage response", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func respond(w http.ResponseWriter, r *http.Request, v any, e error) {
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, v)
}
func root(w http.ResponseWriter, r *http.Request, a auth.Context) bool {
	if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
		problem(w, r, auth.RootRefusal(r.Context()))
		return false
	}
	return true
}
func route(path string) (name, pattern, id, allow string) {
	switch path {
	case "usage/status", "usage/summary", "usage/by-kind", "usage/report", "usage/metrics", "usage/attribution":
		return strings.TrimPrefix(path, "usage/"), "/api/v1/" + path, "", "GET,HEAD"
	case "usage/budgets":
		return "budgets", "/api/v1/" + path, "", "GET,HEAD,PUT"
	case "usage/config":
		return "config", "/api/v1/" + path, "", "PUT"
	case "usage/install", "usage/forecast", "usage/ccusage-check", "ingest/usage":
		return strings.ReplaceAll(path, "usage/", ""), "/api/v1/" + path, "", "POST"
	}
	p := strings.Split(path, "/")
	if len(p) == 3 && p[0] == "sessions" && p[1] != "" && p[2] == "usage" {
		return "session", "/api/v1/sessions/{id}/usage", p[1], "GET,HEAD"
	}
	if len(p) == 4 && p[0] == "workspaces" && p[1] != "" && p[2] == "sessions" && p[3] == "usage" {
		return "workspace", "/api/v1/workspaces/{wid}/sessions/usage", p[1], "GET,HEAD"
	}
	return
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(raw []byte) (int, error) {
	if w.Header().Get("Content-Length") == "" {
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	}
	return len(raw), nil
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	path, ok := strings.CutPrefix(r.URL.EscapedPath(), "/api/v1/")
	name, pattern, id, allow := route(path)
	if !ok || name == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, pattern)
	allowed := false
	for _, m := range strings.Split(allow, ",") {
		allowed = allowed || r.Method == m
	}
	if !allowed {
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	if path == "ingest/usage" {
		h.ingest(w, r)
		return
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
	admin := name == "config" || name == "install" || name == "budgets" && r.Method == "PUT"
	if e = h.o.Policy.Authorize(r, a, pattern, admin); e != nil {
		problem(w, r, e)
		return
	}
	if name == "session" || name == "workspace" {
		parameter := "id"
		if name == "workspace" {
			parameter = "wid"
		}
		decoded, err := url.PathUnescape(id)
		if err != nil || !utf8.ValidString(decoded) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+parameter+"`")
			return
		}
		id = decoded
	}
	h.dispatch(w, r, a, name, id)
}
