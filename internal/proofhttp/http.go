package proofhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/proof"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Secrets SecretReader
	GitHost GitHost
	Store   *state.Store
	Service *proof.Service
	Legacy  *proof.LegacyService
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type Handler struct {
	o      Options
	git    GitHost
	repo   *proof.Repository
	roles  *access.RoleChecker
	routes []route
}
type route struct {
	method, pattern string
	handle          func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)
}

func New(o Options) (*Handler, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Service == nil || o.Legacy == nil || o.Resolve == nil || o.Guard == nil || o.Secrets == nil {
		return nil, errors.New("proof HTTP requires actual state, proof/export services, secret reader, authentication and host credential policy")
	}
	if !o.Service.UsesStore(o.Store) || !o.Legacy.UsesStore(o.Store) {
		return nil, errors.New("proof HTTP services and workspace roles must share the owned store")
	}
	gitHost := o.GitHost
	if gitHost == nil {
		gitHost = defaultGitHost(o.Store, o.Secrets)
	}
	h := &Handler{o: o, git: gitHost, repo: o.Service.Repository(), roles: access.NewRoleChecker(o.Store)}
	h.add("GET", "/workspaces/{id}/proof-packs", h.list)
	h.add("POST", "/workspaces/{id}/proof-packs", h.create)
	h.add("GET", "/proof-packs/{id}", h.detail)
	h.add("POST", "/proof-packs/{id}/artifacts", h.addArtifact)

	h.add("PATCH", "/proof-packs/{id}", h.patch)
	h.add("DELETE", "/proof-packs/{id}", h.remove)
	h.add("POST", "/proof-packs/{id}/waive", h.waive)
	h.add("DELETE", "/proof-artifacts/{id}", h.removeArtifact)
	h.add("GET", "/proof-artifacts/{id}/content", h.content)
	h.add("POST", "/proof-packs/{id}/snapshot", h.createSnapshot)
	h.add("GET", "/proof-packs/{id}/snapshots", h.listSnapshots)
	h.add("GET", "/proof-snapshots/{id}", h.getSnapshot)
	h.add("GET", "/proof-packs/{id}/report", h.report)
	h.add("GET", "/workspaces/{id}/proof-summary", h.summary)
	h.add("POST", "/workspaces/{id}/proof-packs/archive-sessions", h.archive)
	h.add("GET", "/reviews/{review_id}/proof-pack", h.legacyGet)
	h.add("POST", "/reviews/{review_id}/proof-pack/export", h.legacyExport)
	h.add("POST", "/proof-packs/{id}/media", h.media)
	h.add("GET", "/proof-artifacts/{id}/blob", h.blob)
	for _, kind := range []string{"api", "db", "kafka"} {
		h.add("POST", "/proof-packs/{id}/evidence/"+kind, h.evidenceHandler(kind))
	}
	h.add("POST", "/proof-packs/{id}/assemble", h.assemble)
	h.add("GET", "/repos/{id}/proof-config", h.getConfig)
	h.add("PUT", "/repos/{id}/proof-config", h.putConfig)
	h.add("POST", "/proof-packs/{id}/pr-check", h.prCheck)
	h.add("POST", "/proof-packs/{id}/ci-refresh", h.ciRefresh)
	return h, nil
}
func (h *Handler) add(method, path string, fn func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)) {
	h.routes = append(h.routes, route{method, "/api/v1" + path, fn})
}
func match(pattern, path string) (map[string]string, bool) {
	a, b := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(a) != len(b) {
		return nil, false
	}
	params := map[string]string{}
	for i, part := range a {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			if b[i] == "" {
				return nil, false
			}
			value, err := url.PathUnescape(b[i])
			if err != nil {
				return nil, false
			}
			params[part[1:len(part)-1]] = value
		} else if part != b[i] {
			return nil, false
		}
	}
	return params, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, route := range h.routes {
		if _, ok := match(route.pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	allow := []string{}
	for _, route := range h.routes {
		params, ok := match(route.pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, route.pattern)
		allow = append(allow, route.method)
		if route.method == "GET" {
			allow = append(allow, "HEAD")
		}
		if r.Method != route.method && !(r.Method == "HEAD" && route.method == "GET") {
			continue
		}
		a, err := h.o.Resolve(r)
		if err != nil {
			problem(w, r, err)
			return
		}
		if err = h.o.Guard(r, a, route.pattern); err != nil {
			problem(w, r, err)
			return
		}
		// Feature/auth middleware runs before the source Path<Id> extractor.
		// Keep the matched template for that policy, then reject invalid UTF8
		// before any handler query/body extraction or repository lookup.
		for key, value := range params {
			if !utf8.ValidString(value) {
				httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
				return
			}
		}
		route.handle(w, r, a, params)
		return
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
}
func problem(w http.ResponseWriter, r *http.Request, err error) {
	status, body := core.AsProblem(err)
	writeJSON(w, r, status, body)
}
func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		status = 500
		data = []byte(`{"code":"internal","message":"internal: JSON encoding failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(data)
	}
}
func (h *Handler) check(ctx context.Context, a auth.Context, workspace string, role auth.Role) error {
	return h.roles.Check(ctx, a.EffectiveUser, workspace, role)
}
func (h *Handler) packFor(ctx context.Context, a auth.Context, id string, role auth.Role) (proof.Pack, error) {
	p, err := h.repo.GetPack(ctx, id)
	if err != nil {
		return p, err
	}
	return p, h.check(ctx, a, p.WorkspaceID, role)
}
