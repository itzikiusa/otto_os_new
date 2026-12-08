// Package projectshttp implements the common Projects routes over the canonical
// Swarm rows. Saved paths/references remain opaque; no execution is inferred.
package projectshttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/projectsrepo"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmodel"
	"otto/internal/sourceform"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Guard must be the host's real managed-session admission check, using the
// selected Store. It is mandatory; feature, scope and role checks are concrete.
type RequestGuard func(*http.Request, auth.Context, string) error
type Options struct {
	Store   *state.Store
	Repo    *projectsrepo.Repository
	Resolve func(*http.Request) (auth.Context, error)
	Guard   RequestGuard
}
type handler struct {
	o         Options
	roles     *access.RoleChecker
	grants    *access.GrantsRepo
	resources *resourceaccess.Checker
}

func New(o Options) (http.Handler, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || !o.Repo.UsesStore(o.Store) || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("Projects HTTP requires actual same-state repository, authentication and managed-session guard")
	}
	return &handler{o, access.NewRoleChecker(o.Store), access.NewGrantsRepo(o.Store), resourceaccess.New(o.Store)}, nil
}

type Binding struct{ Method, Pattern string }

var bindings = []Binding{{"GET", "/api/v1/workspaces/{id}/projects"}, {"POST", "/api/v1/workspaces/{id}/projects"}, {"GET", "/api/v1/projects/{id}"}, {"PUT", "/api/v1/projects/{id}"}, {"GET", "/api/v1/projects/{id}/sessions"}}

func Bindings() []Binding { return append([]Binding{}, bindings...) }
func match(pattern, path string) (string, bool) {
	a, b := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(a) != len(b) {
		return "", false
	}
	id := ""
	for i, s := range a {
		if s == "{id}" {
			if b[i] == "" {
				return "", false
			}
			id = b[i]
		} else if b[i] != s {
			return "", false
		}
	}
	return id, true
}
func HandlesHTTP(escapedPath string) bool {
	for _, b := range bindings {
		if _, ok := match(b.Pattern, escapedPath); ok {
			return true
		}
	}
	return false
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func respond(w http.ResponseWriter, status int, v any) {
	b, e := orderedjson.Marshal(v)
	if e != nil {
		problem(w, core.Error{Kind: core.Internal, Detail: "response serialization failed"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
func problem(w http.ResponseWriter, e error) { status, p := core.AsProblem(e); respond(w, status, p) }
func deny(s string) error                    { return core.Error{Kind: core.Forbidden, Detail: s} }
func (h *handler) admit(r *http.Request, a auth.Context, pattern string) error {
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if a.MCPOnly {
		return deny("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	// No Projects route has an Admin/Secret credential-class tag. The real host
	// read-only guard precedes the share branch, matching feature_guard.rs.
	if e := h.o.Guard(r, a, pattern); e != nil {
		return e
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return deny("share requires email-OTP verification")
		}
		return deny("share token is scoped to a single session")
	}
	need := access.Edit
	if r.Method == "GET" {
		need = access.View
	}
	return h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	allow := []string{}
	for _, b := range bindings {
		id, ok := match(b.Pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, b.Pattern)
		allow = append(allow, b.Method)
		if b.Method == "GET" {
			allow = append(allow, "HEAD")
		}
		if r.Method != b.Method && !(b.Method == "GET" && r.Method == "HEAD") {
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
		if e = h.admit(r, a, b.Pattern); e != nil {
			problem(w, e)
			return
		}
		id, e = url.PathUnescape(id)
		if e != nil || !utf8.ValidString(id) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
			return
		}
		h.serve(w, r, a, b, id)
		return
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
	} else {
		w.WriteHeader(404)
	}
}
func decodeInput(w http.ResponseWriter, r *http.Request, update bool) (projectsrepo.ProjectInput, int64, bool) {
	inputSchema := projectsrepo.InputSchema()
	schema := inputSchema
	if update {
		schema = httpjson.Schema{Name: "UpdateProjectReq", Fields: []httpjson.Field{{Name: "context_version", Kind: httpjson.Int64, Required: true}}, Flatten: &inputSchema}
	}
	f, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return projectsrepo.ProjectInput{}, 0, false
	}
	raw, e := json.Marshal(f)
	if e != nil {
		problem(w, core.Error{Kind: core.Internal, Detail: e.Error()})
		return projectsrepo.ProjectInput{}, 0, false
	}
	var input projectsrepo.ProjectInput
	if e = json.Unmarshal(raw, &input); e != nil {
		problem(w, core.Error{Kind: core.Internal, Detail: e.Error()})
		return input, 0, false
	}
	var version int64
	if update {
		_ = json.Unmarshal(f["context_version"], &version)
	}
	return input, version, true
}
func limitQuery(w http.ResponseWriter, r *http.Request) (int64, bool) {
	limit := int64(200)
	seen := false
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		if sourceform.DecodeComponent(k) != "limit" {
			continue
		}
		if seen {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `limit`")
			return 0, false
		}
		seen = true
		v = sourceform.DecodeComponent(v)
		n, e := strconv.ParseInt(v, 10, 64)
		if e != nil {
			message := "invalid digit found in string"
			if v == "" {
				message = "cannot parse integer from empty string"
			} else if errors.Is(e, strconv.ErrRange) {
				message = "number too large to fit in target type"
				if strings.HasPrefix(v, "-") {
					message = "number too small to fit in target type"
				}
			}
			httpjson.Text(w, 400, "Failed to deserialize query string: limit: "+message)
			return 0, false
		}
		limit = n
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	return limit, true
}
func (h *handler) serve(w http.ResponseWriter, r *http.Request, a auth.Context, b Binding, id string) {
	ctx := r.Context()
	repo := h.o.Repo
	switch b.Pattern {
	case "/api/v1/workspaces/{id}/projects":
		if b.Method == "GET" {
			if e := h.roles.Check(ctx, a.EffectiveUser, id, auth.Viewer); e != nil {
				problem(w, e)
				return
			}
			rows, e := repo.List(ctx, id)
			if e != nil {
				problem(w, e)
			} else {
				respond(w, 200, rows)
			}
			return
		}
		input, _, ok := decodeInput(w, r, false)
		if !ok {
			return
		}
		if e := h.roles.Check(ctx, a.EffectiveUser, id, auth.Editor); e != nil {
			problem(w, e)
			return
		}
		p, e := repo.Create(ctx, id, a.EffectiveUser.ID, input)
		if e != nil {
			problem(w, e)
		} else {
			respond(w, 200, p)
		}
	case "/api/v1/projects/{id}":
		var input projectsrepo.ProjectInput
		var version int64
		if b.Method == "PUT" {
			var ok bool
			input, version, ok = decodeInput(w, r, true)
			if !ok {
				return
			}
		}
		p, e := repo.Get(ctx, id)
		if e != nil {
			problem(w, e)
			return
		}
		role := auth.Viewer
		if b.Method == "PUT" {
			role = auth.Editor
		}
		if e = h.roles.Check(ctx, a.EffectiveUser, p.WorkspaceID, role); e != nil {
			problem(w, e)
			return
		}
		if b.Method == "PUT" {
			p, e = repo.Update(ctx, id, input, version)
		}
		if e != nil {
			problem(w, e)
		} else {
			respond(w, 200, p)
		}
	case "/api/v1/projects/{id}/sessions":
		limit, ok := limitQuery(w, r)
		if !ok {
			return
		}
		p, e := repo.Get(ctx, id)
		if e != nil {
			problem(w, e)
			return
		}
		if e = h.roles.Check(ctx, a.EffectiveUser, p.WorkspaceID, auth.Viewer); e != nil {
			problem(w, e)
			return
		}
		admin := a.EffectiveUser.IsRoot || h.roles.Check(ctx, a.EffectiveUser, p.WorkspaceID, auth.Admin) == nil
		var owner *string
		if !admin {
			owner = &a.EffectiveUser.ID
		}
		visible := []sessionmodel.Session{}
		var before *projectsrepo.SessionCursor
		for int64(len(visible)) < limit {
			page, e := repo.SessionPage(ctx, id, p.WorkspaceID, owner, before, 200)
			if e != nil {
				problem(w, e)
				return
			}
			if len(page.Items) == 0 {
				break
			}
			before = page.Next
			rows := h.resources.CheckMany(ctx, a.EffectiveUser, page.Items)
			remaining := int(limit) - len(visible)
			if len(rows) > remaining {
				rows = rows[:remaining]
			}
			visible = append(visible, rows...)
		}
		respond(w, 200, visible)
	}
}
