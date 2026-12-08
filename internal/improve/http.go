package improve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/sourceform"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

// HTTPOptions borrows the concrete engine. The host owns authentication,
// central credential policy, HTTP admission/body interruption and request join;
// it joins these handlers before Engine.Close and all borrowed authorities.
type HTTPOptions struct {
	Engine  *Engine
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type improveHTTP struct {
	o      HTTPOptions
	roles  *access.RoleChecker
	grants *access.GrantsRepo
}

func NewHTTP(o HTTPOptions) (http.Handler, error) {
	if o.Engine == nil || o.Engine.ctx == nil || o.Engine.FeedbackService == nil || o.Engine.o.Store == nil || o.Engine.o.Store.Reader == nil || o.Engine.o.Store.Writer == nil || o.Resolve == nil || o.Guard == nil {
		return nil, fmt.Errorf("improve HTTP requires constructed engine, actual state, authentication and host credential guard")
	}
	return &improveHTTP{o, access.NewRoleChecker(o.Engine.o.Store), access.NewGrantsRepo(o.Engine.o.Store)}, nil
}

type HTTPBinding struct{ Method, Pattern string }
type improveRoute struct {
	HTTPBinding
	kind string
}

var improveRoutes = []improveRoute{
	{HTTPBinding{"GET", "/api/v1/workspaces/{id}/self-improvement"}, "config"}, {HTTPBinding{"PUT", "/api/v1/workspaces/{id}/self-improvement"}, "config"},
	{HTTPBinding{"POST", "/api/v1/workspaces/{id}/self-improvement/run"}, "run_now"},
	{HTTPBinding{"GET", "/api/v1/workspaces/{id}/improvement/runs"}, "runs"}, {HTTPBinding{"GET", "/api/v1/improvement/runs/{run_id}"}, "run"},
	{HTTPBinding{"GET", "/api/v1/workspaces/{id}/improvement/edits"}, "edits"},
	{HTTPBinding{"POST", "/api/v1/improvement/edits/{eid}/approve"}, "approve"}, {HTTPBinding{"POST", "/api/v1/improvement/edits/{eid}/reject"}, "reject"}, {HTTPBinding{"POST", "/api/v1/improvement/edits/{eid}/rollback"}, "rollback"},
	{HTTPBinding{"POST", "/api/v1/sessions/{id}/evolve"}, "evolve"},
}

func HTTPBindings() []HTTPBinding {
	out := make([]HTTPBinding, len(improveRoutes))
	for i, r := range improveRoutes {
		out[i] = r.HTTPBinding
	}
	return out
}
func improveMatch(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	out := map[string]string{}
	for i, part := range want {
		if strings.HasPrefix(part, "{") {
			if got[i] == "" {
				return nil, false
			}
			key := strings.Trim(part, "{}")
			value, err := url.PathUnescape(got[i])
			if err != nil {
				return nil, false
			}
			out[key] = value
			if !utf8.ValidString(value) && out["_path_error"] == "" {
				out["_path_error"] = "Invalid URL: Invalid UTF-8 in `" + key + "`"
			}
		} else if part != got[i] {
			return nil, false
		}
	}
	return out, true
}
func (h *improveHTTP) Handles(r *http.Request) bool {
	for _, route := range improveRoutes {
		if _, ok := improveMatch(route.Pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}

type improveHeadWriter struct{ http.ResponseWriter }

func (w improveHeadWriter) Write(raw []byte) (int, error) { return len(raw), nil }
func (w improveHeadWriter) Unwrap() http.ResponseWriter   { return w.ResponseWriter }
func improveJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	raw, err := orderedjson.Marshal(value)
	if err != nil {
		status = 500
		raw = []byte(`{"code":"internal","message":"internal: JSON encoding failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func improveProblem(w http.ResponseWriter, r *http.Request, err error) {
	status, body := core.AsProblem(err)
	improveJSON(w, r, status, body)
}
func (h *improveHTTP) authorize(r *http.Request, route improveRoute) (auth.Context, error) {
	a, err := h.o.Resolve(r)
	if err != nil {
		return a, err
	}
	if a.EffectiveUser.ID == "" {
		return a, core.Error{Kind: core.Unauthorized}
	}
	if a.MCPOnly {
		return a, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && a.Scope == nil && !a.MCPOnly
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if err := h.o.Guard(r, a, route.Pattern); err != nil {
		return a, err
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		return a, core.Error{Kind: core.Forbidden, Detail: detail}
	}
	need := access.Edit
	if read {
		need = access.View
	} else if route.kind == "config" {
		need = access.Admin
	}
	return a, h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.SelfImprovement, need, "requires self_improvement:"+need.String())
}
func (h *improveHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = improveHeadWriter{w}
	}
	allow := []string{}
	for _, route := range improveRoutes {
		p, ok := improveMatch(route.Pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, route.Pattern)
		allow = append(allow, route.Method)
		if route.Method == "GET" {
			allow = append(allow, "HEAD")
		}
		if r.Method != route.Method && !(r.Method == "HEAD" && route.Method == "GET") {
			continue
		}
		a, err := h.authorize(r, route)
		if err != nil {
			improveProblem(w, r, err)
			return
		}
		if p["_path_error"] != "" {
			httpjson.Text(w, 400, p["_path_error"])
			return
		}
		h.handle(w, r, a, route.kind, p)
		return
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	w.WriteHeader(404)
}
func improveStatusQuery(w http.ResponseWriter, r *http.Request) (EditStatus, bool) {
	var value *string
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		key, v, _ := strings.Cut(pair, "=")
		if sourceform.DecodeComponent(key) != "status" {
			continue
		}
		if value != nil {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `status`")
			return "", false
		}
		s := sourceform.DecodeComponent(v)
		value = &s
	}
	if value != nil {
		switch EditStatus(*value) {
		case EditPending, EditApplied, EditRejected, EditRolledBack, EditConflict:
			return EditStatus(*value), true
		}
	}
	return EditPending, true
}
func (h *improveHTTP) handle(w http.ResponseWriter, r *http.Request, a auth.Context, kind string, p map[string]string) {
	ctx := r.Context()
	e := h.o.Engine
	role := func(workspace string, min auth.Role) bool {
		if err := h.roles.Check(ctx, a.EffectiveUser, workspace, min); err != nil {
			improveProblem(w, r, err)
			return false
		}
		return true
	}
	switch kind {
	case "config":
		if r.Method == "PUT" {
			fields, ok := httpjson.Decode(w, r, updateConfigSchema)
			if !ok {
				return
			}
			projectUnitEnums(fields, updateConfigSchema)
			raw, _ := json.Marshal(fields)
			req := UpdateConfigRequest{Providers: []string{"claude"}}
			if err := json.Unmarshal(raw, &req); err != nil {
				improveProblem(w, r, internalError(err.Error()))
				return
			}
			if !role(p["id"], auth.Admin) {
				return
			}
			cfg, err := e.UpdateConfig(ctx, p["id"], req)
			if err != nil {
				improveProblem(w, r, err)
				return
			}
			improveJSON(w, r, 200, cfg)
		} else {
			if !role(p["id"], auth.Viewer) {
				return
			}
			cfg, err := e.GetConfig(ctx, p["id"])
			if err != nil {
				improveProblem(w, r, err)
				return
			}
			improveJSON(w, r, 200, cfg)
		}
	case "run_now":
		if !role(p["id"], auth.Editor) {
			return
		}
		row, err := e.queueWorkspaceRun(ctx, p["id"])
		if err != nil {
			improveProblem(w, r, err)
			return
		}
		improveJSON(w, r, 200, struct {
			RunID string `json:"run_id"`
		}{row.ID})
	case "runs":
		if !role(p["id"], auth.Viewer) {
			return
		}
		rows, err := e.ListRuns(ctx, p["id"], 50)
		if err != nil {
			improveProblem(w, r, err)
			return
		}
		improveJSON(w, r, 200, rows)
	case "run":
		row, err := e.GetRun(ctx, p["run_id"])
		if err != nil {
			improveProblem(w, r, err)
			return
		}
		if !role(row.WorkspaceID, auth.Viewer) {
			return
		}
		edits, err := e.ListEditsByRun(ctx, row.ID)
		if err != nil {
			improveProblem(w, r, err)
			return
		}
		body := orderedjson.New()
		body.Set("run", row)
		body.Set("edits", edits)
		improveJSON(w, r, 200, body)
	case "edits":
		status, ok := improveStatusQuery(w, r)
		if !ok {
			return
		}
		if !role(p["id"], auth.Viewer) {
			return
		}
		rows, err := e.ListEditsByStatus(ctx, p["id"], status)
		if err != nil {
			improveProblem(w, r, err)
			return
		}
		improveJSON(w, r, 200, rows)
	case "approve", "reject", "rollback":
		row, err := e.GetEdit(ctx, p["eid"])
		if err != nil {
			improveProblem(w, r, err)
			return
		}
		if !role(row.WorkspaceID, auth.Editor) {
			return
		}
		switch kind {
		case "approve":
			row, err = e.ApproveEdit(ctx, row.ID, a.EffectiveUser.ID)
		case "reject":
			row, err = e.RejectEdit(ctx, row.ID, a.EffectiveUser.ID)
		case "rollback":
			row, err = e.RollbackEdit(ctx, row.ID, a.EffectiveUser.ID)
		}
		if err != nil {
			improveProblem(w, r, err)
			return
		}
		improveJSON(w, r, 200, row)
	case "evolve":
		row, err := e.sessions.Get(ctx, p["id"])
		if err != nil {
			improveProblem(w, r, err)
			return
		}
		if !role(row.WorkspaceID, auth.Editor) {
			return
		}
		run, err := e.queueSessionEvolve(ctx, row)
		if err != nil {
			improveProblem(w, r, err)
			return
		}
		improveJSON(w, r, 200, struct {
			RunID string `json:"run_id"`
		}{run.ID})
	}
}
