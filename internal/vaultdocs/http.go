package vaultdocs

import (
	"fmt"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/sourceform"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

// NewHTTPOptions borrows the actual constructed service. The host supplies its
// authentication and credential guard and owns mounting/body interruption.
type NewHTTPOptions struct {
	Service *Service
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type docsHTTP struct {
	o      NewHTTPOptions
	grants *access.GrantsRepo
}
type HTTPBinding struct{ Method, Pattern string }
type docsHTTPRoute struct {
	HTTPBinding
	kind string
}

var docsHTTPRoutes = []docsHTTPRoute{
	{HTTPBinding{"POST", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/run"}, "start"},
	{HTTPBinding{"POST", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/refine"}, "refine"},
	{HTTPBinding{"GET", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/refine-session"}, "refine_session"},
	{HTTPBinding{"DELETE", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/refine-session"}, "refine_reset"},
	{HTTPBinding{"GET", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/runs"}, "list"},
	{HTTPBinding{"GET", "/api/v1/vault/docs-agents/runs/{run_id}"}, "get"},
	{HTTPBinding{"DELETE", "/api/v1/vault/docs-agents/runs/{run_id}"}, "delete"},
	{HTTPBinding{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/cancel"}, "cancel"},
	{HTTPBinding{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/resolve"}, "resolve"},
	{HTTPBinding{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/agents/{index}/retry"}, "retry_agent"},
	{HTTPBinding{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/summarizer/retry"}, "retry_summarizer"},
	{HTTPBinding{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/review/rounds/{iteration}/reviewers/{index}/retry"}, "retry_reviewer"},
	{HTTPBinding{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/review/rounds/{iteration}/revision/retry"}, "retry_revision"},
}

func HTTPBindings() []HTTPBinding {
	out := make([]HTTPBinding, len(docsHTTPRoutes))
	for i, b := range docsHTTPRoutes {
		out[i] = b.HTTPBinding
	}
	return out
}
func NewHTTP(o NewHTTPOptions) (http.Handler, error) {
	s := o.Service
	if s == nil || s.ctx == nil || s.cancel == nil || s.store == nil || s.store.Reader == nil || s.store.Writer == nil || s.repo == nil || !s.repo.UsesStore(s.store) || s.vault == nil || s.vault.Store() == nil || s.vault.Store().Pool() != s.store || s.library == nil || s.manager == nil || !s.manager.UsesStore(s.store) || !s.manager.UsesProviders(s.providers) || !s.manager.UsesHome(s.home) || s.turns == nil || !s.turns.UsesManager(s.manager) || s.resolver == nil || !s.resolver.DependenciesMatch(s.store, s.providers) || s.roles == nil || !s.roles.UsesStore(s.store) || s.trust == nil || !s.trust.UsesHome(s.home) || o.Resolve == nil || o.Guard == nil {
		return nil, fmt.Errorf("vault docs HTTP requires constructed actual shared services, authentication and host credential guard")
	}
	return &docsHTTP{o: o, grants: access.NewGrantsRepo(s.store)}, nil
}
func docsHTTPMatch(pattern, path string) (map[string]string, bool) {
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
			value, e := url.PathUnescape(got[i])
			if e != nil {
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

// MatchedTemplate is the same winning binding used by the HTTP selector.
func MatchedTemplate(path string) string {
	for _, b := range docsHTTPRoutes {
		if _, ok := docsHTTPMatch(b.Pattern, path); ok {
			return b.Pattern
		}
	}
	return ""
}
func (h *docsHTTP) Handles(r *http.Request) bool { return MatchedTemplate(r.URL.EscapedPath()) != "" }

type docsHTTPHeadWriter struct{ http.ResponseWriter }

func (w docsHTTPHeadWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w docsHTTPHeadWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func docsHTTPJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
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
func docsHTTPProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, value := core.AsProblem(e)
	docsHTTPJSON(w, r, status, value)
}
func (h *docsHTTP) authorize(r *http.Request, pattern string) (auth.Context, error) {
	a, e := h.o.Resolve(r)
	if e != nil {
		return a, e
	}
	if a.EffectiveUser.ID == "" {
		return a, core.Error{Kind: core.Unauthorized}
	}
	if a.MCPOnly {
		return a, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
	}
	read := r.Method == "GET" || r.Method == "HEAD"
	credentialRead := read || r.Method == "OPTIONS"
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && a.Scope == nil && !a.MCPOnly
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !credentialRead}))
	if e = h.o.Guard(r, a, pattern); e != nil {
		return a, e
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		return a, core.Error{Kind: core.Forbidden, Detail: detail}
	}
	need := access.Edit
	if r.Method == "GET" {
		need = access.View
	}
	return a, h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Product, need, "requires product:"+need.String())
}
func (h *docsHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = docsHTTPHeadWriter{w}
	}
	matching := []docsHTTPRoute{}
	var params map[string]string
	selected := -1
	allow := []string{}
	for _, route := range docsHTTPRoutes {
		p, ok := docsHTTPMatch(route.Pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		if params == nil {
			params = p
		}
		matching = append(matching, route)
		allow = append(allow, route.Method)
		if route.Method == "GET" {
			allow = append(allow, "HEAD")
		}
		if r.Method == route.Method || (r.Method == "HEAD" && route.Method == "GET") {
			selected = len(matching) - 1
		}
	}
	if len(matching) == 0 {
		w.WriteHeader(404)
		return
	}
	// A matching path belongs to this boundary even for unsupported methods.
	// Authentication and host restrictions precede method/Allow disclosure.
	telemetryrequest.SelectedRoute(r, matching[0].Pattern)
	a, e := h.authorize(r, matching[0].Pattern)
	if e != nil {
		docsHTTPProblem(w, r, e)
		return
	}
	if selected < 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(405)
		return
	}
	if params["_path_error"] != "" {
		httpjson.Text(w, 400, params["_path_error"])
		return
	}
	route := matching[selected]
	parsePath := func(key, label string, index, bits int, signed bool) bool {
		raw, exists := params[key]
		if !exists {
			return true
		}
		valid := false
		if signed {
			n, e := strconv.ParseInt(raw, 10, bits)
			valid = e == nil
			if valid {
				params[key] = strconv.FormatInt(n, 10)
			}
		} else {
			text := strings.TrimPrefix(raw, "+")
			n, e := strconv.ParseUint(text, 10, bits)
			valid = e == nil
			if valid {
				params[key] = strconv.FormatUint(n, 10)
			}
		}
		if !valid {
			httpjson.Text(w, 400, fmt.Sprintf("Invalid URL: Cannot parse value at index %d with value `%s` to a `%s`", index, raw, label))
		}
		return valid
	}
	if !parsePath("id", "i64", 1, 64, true) || !parsePath("iteration", "u8", 1, 8, false) {
		return
	}
	indexPosition := 1
	if route.kind == "retry_reviewer" {
		indexPosition = 2
	}
	if !parsePath("index", "usize", indexPosition, strconv.IntSize, false) {
		return
	}
	h.handle(w, r, a, route.kind, params)
}

var resolveRunHTTPSchema = serdejson.Schema{Name: "ResolveReq", Fields: []serdejson.Field{{Name: "outcome", Kind: serdejson.String, Required: true}}}

func docsHTTPFields(w http.ResponseWriter, r *http.Request, schema serdejson.Schema) ([]byte, bool) {
	fields, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return nil, false
	}
	raw, e := sourceFieldsJSON(fields, schema)
	if e != nil {
		docsHTTPProblem(w, r, core.Error{Kind: core.Internal, Detail: "decode docs request: " + e.Error()})
		return nil, false
	}
	return raw, true
}
func docsHTTPQuery(w http.ResponseWriter, r *http.Request, key string, required bool) (*string, bool) {
	var out *string
	for _, pair := range sourceform.Pairs(r.URL.RawQuery) {
		if pair.Key != key {
			continue
		}
		if out != nil {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
			return nil, false
		}
		v := pair.Value
		out = &v
	}
	if required && out == nil {
		httpjson.Text(w, 400, "Failed to deserialize query string: missing field `"+key+"`")
		return nil, false
	}
	return out, true
}

// Rust integer parsing checks each digit and overflow in encounter order.
func docsHTTPQueryI64(raw string) (int64, string) {
	if raw == "" {
		return 0, "cannot parse integer from empty string"
	}
	negative := false
	text := raw
	if text[0] == '-' || text[0] == '+' {
		negative = text[0] == '-'
		text = text[1:]
	}
	if text == "" {
		return 0, "invalid digit found in string"
	}
	limit := uint64(1)<<63 - 1
	if negative {
		limit++
	}
	var n uint64
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c < '0' || c > '9' {
			return 0, "invalid digit found in string"
		}
		digit := uint64(c - '0')
		if n > (limit-digit)/10 {
			if negative {
				return 0, "number too small to fit in target type"
			}
			return 0, "number too large to fit in target type"
		}
		n = n*10 + digit
	}
	if negative {
		if n == uint64(1)<<63 {
			return -1 << 63, ""
		}
		return -int64(n), ""
	}
	return int64(n), ""
}
func (h *docsHTTP) handle(w http.ResponseWriter, r *http.Request, a auth.Context, kind string, p map[string]string) {
	s := h.o.Service
	ctx, u := r.Context(), a.EffectiveUser
	var value any
	var e error
	status := 200
	id, _ := strconv.ParseInt(p["id"], 10, 64)
	index, _ := strconv.ParseUint(p["index"], 10, strconv.IntSize)
	iteration, _ := strconv.ParseUint(p["iteration"], 10, 8)
	switch kind {
	case "start":
		raw, ok := docsHTTPFields(w, r, runRequestSchema)
		if !ok {
			return
		}
		var q RunRequest
		q, e = DecodeRunRequest(raw)
		if e == nil {
			value, e = s.StartRun(ctx, u, p["ws"], id, q)
		}
	case "refine":
		raw, ok := docsHTTPFields(w, r, refineRequestSchema)
		if !ok {
			return
		}
		var q RefineRequest
		q, e = DecodeRefineRequest(raw)
		if e == nil {
			value, e = s.Refine(ctx, u, p["ws"], id, q)
		}
	case "refine_session", "refine_reset":
		path, ok := docsHTTPQuery(w, r, "path", true)
		if !ok {
			return
		}
		if kind == "refine_session" {
			value, e = s.RefineSession(ctx, u, p["ws"], id, *path)
		} else {
			value, e = s.ResetRefineSession(ctx, u, p["ws"], id, *path)
		}
	case "list":
		raw, ok := docsHTTPQuery(w, r, "limit", false)
		if !ok {
			return
		}
		var limit *int64
		if raw != nil {
			n, message := docsHTTPQueryI64(*raw)
			if message != "" {
				httpjson.Text(w, 400, "Failed to deserialize query string: limit: "+message)
				return
			}
			limit = &n
		}
		value, e = s.ListRuns(ctx, u, p["ws"], id, limit)
	case "get":
		value, e = s.GetRun(ctx, u, p["run_id"])
	case "delete":
		e = s.DeleteRun(ctx, u, p["run_id"])
		status = 204
	case "cancel":
		e = s.CancelRun(ctx, u, p["run_id"])
		status = 204
	case "resolve":
		fields, ok := httpjson.Decode(w, r, resolveRunHTTPSchema)
		if !ok {
			return
		}
		outcome := httpjson.StringField(fields, "outcome")
		value, e = s.ResolveRun(ctx, u, p["run_id"], *outcome)
	case "retry_agent":
		e = s.RetryAgent(ctx, u, p["run_id"], uint(index))
		status = 202
	case "retry_summarizer":
		e = s.RetrySummarizer(ctx, u, p["run_id"])
		status = 202
	case "retry_reviewer":
		e = s.RetryReviewer(ctx, u, p["run_id"], uint8(iteration), uint(index))
		status = 202
	case "retry_revision":
		e = s.RetryRevision(ctx, u, p["run_id"], uint8(iteration))
		status = 202
	}
	if e != nil {
		docsHTTPProblem(w, r, e)
		return
	}
	if status == 204 || status == 202 {
		if status == 202 {
			w.Header().Set("Content-Length", "0")
		}
		w.WriteHeader(status)
		return
	}
	docsHTTPJSON(w, r, status, value)
}
