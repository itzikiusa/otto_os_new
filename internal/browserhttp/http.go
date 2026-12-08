// Package browserhttp exposes only implemented Browser reader/tab/mark and
// credential bindings. Primary login, agent turns, vault, proxy and live are
// separate pending groups; no placeholder success routes are registered.
package browserhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/browser"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/netguard"
	"otto/internal/rustdebug"
	"otto/internal/rustutf8"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Reader interface {
	PageShared(context.Context, string, string, bool) (browser.Page, error)
	QueryShared(context.Context, string, string, string, bool) ([]browser.MatchedNode, error)
}
type Policy interface {
	Authorize(*http.Request, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
}

// LiveCloser, when supplied by a real started live-runtime owner, closes the
// deleted tab's session. Nil means no live runtime exists in this route group.
type LiveCloser interface {
	CloseTab(context.Context, string, string) error
}
type Options struct {
	Store        *state.Store
	Secrets      secrets.SecretStore
	Events       *events.Bus
	Resolve      func(*http.Request) (auth.Context, error)
	Policy       Policy
	Reader       Reader
	Parser       sqlast.HTMLParser
	Guard        *netguard.Guard
	Live         LiveCloser
	PlanTabPatch TabPatchPlanner
}
type route struct{ method, path, action string }
type Handler struct {
	o           Options
	tabs        *browser.TabsRepo
	marks       *browser.AnnotationsRepo
	creds       *browser.CredentialsRepo
	credentials *browser.CredentialService
	routes      []route
}

func NewReaderRoutes(o Options) (*Handler, error) {
	if o.Store == nil || nilDependency(o.Secrets) || o.Events == nil || o.Resolve == nil || nilDependency(o.Policy) || nilDependency(o.Reader) || nilDependency(o.Parser) || o.Guard == nil {
		return nil, errors.New("browser HTTP requires actual state, SecretStore, events, auth, policy, reader, parser and netguard")
	}
	if nilDependency(o.Live) {
		o.Live = nil
	}
	tabs, e := browser.NewTabsRepo(o.Store)
	if e != nil {
		return nil, e
	}
	marks, e := browser.NewAnnotationsRepo(o.Store)
	if e != nil {
		return nil, e
	}
	creds, e := browser.NewCredentialsRepo(o.Store)
	if e != nil {
		return nil, e
	}
	svc, e := browser.NewCredentialService(creds, o.Secrets)
	if e != nil {
		return nil, e
	}
	h := &Handler{o: o, tabs: tabs, marks: marks, creds: creds, credentials: svc}
	for _, rt := range []route{
		{"GET", "/workspaces/{wid}/browser/tabs", "tabs.list"}, {"POST", "/workspaces/{wid}/browser/tabs", "tabs.create"},
		{"PATCH", "/browser/tabs/{id}", "tabs.patch"}, {"DELETE", "/browser/tabs/{id}", "tabs.delete"},
		{"GET", "/workspaces/{wid}/browser/page", "page"}, {"GET", "/workspaces/{wid}/browser/query", "query"},
		{"GET", "/workspaces/{wid}/browser/annotations", "marks.list"}, {"POST", "/workspaces/{wid}/browser/annotations", "marks.create"},
		{"PATCH", "/browser/annotations/{id}", "marks.patch"}, {"DELETE", "/browser/annotations/{id}", "marks.delete"},
		{"GET", "/workspaces/{wid}/browser/credentials", "creds.list"}, {"POST", "/workspaces/{wid}/browser/credentials", "creds.create"},
		{"PATCH", "/browser/credentials/{id}", "creds.patch"}, {"DELETE", "/browser/credentials/{id}", "creds.delete"},
		{"POST", "/browser/credentials/{id}/reveal", "creds.reveal"},
	} {
		rt.path = "/api/v1" + rt.path
		h.routes = append(h.routes, rt)
	}
	return h, nil
}
func nilDependency(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}
func match(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	out := map[string]string{}
	for i, s := range want {
		if strings.HasPrefix(s, "{") {
			if got[i] == "" {
				return nil, false
			}
			value, e := url.PathUnescape(got[i])
			if e != nil {
				return nil, false
			}
			out[strings.Trim(s, "{}")] = value
		} else if s != got[i] {
			return nil, false
		}
	}
	return out, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, rt := range h.routes {
		if _, ok := match(rt.path, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}

type headResponse struct{ http.ResponseWriter }

func (headResponse) Write(p []byte) (int, error) { return len(p), nil }
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	allow := []string{}
	var fallback route
	for _, rt := range h.routes {
		params, ok := match(rt.path, r.URL.EscapedPath())
		if !ok {
			continue
		}
		if len(allow) == 0 {
			fallback = rt
		}
		allow = append(allow, rt.method)
		if rt.method == "GET" {
			allow = append(allow, "HEAD")
		}
		if r.Method != rt.method && !(r.Method == "HEAD" && rt.method == "GET") {
			continue
		}
		telemetryrequest.SelectedRoute(r, rt.path)
		actor, ok := h.admit(w, r, rt)
		if !ok {
			return
		}
		for key, value := range params {
			if !utf8.ValidString(value) {
				httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
				return
			}
		}
		h.dispatch(w, r, actor, rt.action, params)
		return
	}
	if len(allow) > 0 {
		telemetryrequest.SelectedRoute(r, fallback.path)
		if _, ok := h.admit(w, r, fallback); !ok {
			return
		}
		sort.Strings(allow)
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	w.WriteHeader(404)
}
func (h *Handler) admit(w http.ResponseWriter, r *http.Request, rt route) (auth.Context, bool) {
	actor, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return actor, false
	}
	if actor.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return actor, false
	}
	if actor.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return actor, false
	}
	human := actor.ManagedSessionID == nil && actor.MCPSessionID == nil && actor.Scope == nil
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if rt.action == "creds.reveal" && !human {
		problem(w, r, forbidden("an agent session's credential cannot reveal or mint credentials — a person signed in to Otto must do this"))
		return actor, false
	}
	if e = h.o.Policy.Authorize(r, actor, rt.path); e != nil {
		problem(w, r, e)
		return actor, false
	}
	if actor.Scope != nil {
		message := "share token is scoped to a single session"
		if actor.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(message))
		return actor, false
	}
	cap := access.Edit
	// The source feature policy tests GET literally. Axum's derived HEAD
	// handler keeps Viewer workspace membership but still requires Browser:Edit.
	if r.Method == http.MethodGet && (rt.action == "tabs.list" || rt.action == "marks.list") {
		cap = access.View
	}
	if e = access.NewGrantsRepo(h.o.Store).CheckGlobal(r.Context(), actor.EffectiveUser, access.Browser, cap, "requires browser:"+cap.String()); e != nil {
		problem(w, r, e)
		return actor, false
	}
	return actor, true
}
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func invalid(s string) error   { return core.Error{Kind: core.Invalid, Detail: s} }
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(value); e != nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: "response serialization failed"})
		return
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func (h *Handler) workspace(w http.ResponseWriter, r *http.Request, a auth.Context, wid string, role auth.Role) bool {
	e := h.o.Policy.Workspace(r.Context(), a, wid, role)
	if e != nil {
		problem(w, r, e)
		return false
	}
	return true
}
func engineError(e error) error {
	var ee *browser.EngineError
	if !errors.As(e, &ee) {
		return e
	}
	switch ee.Kind {
	case browser.TooLarge:
		return core.Error{Kind: core.PayloadTooLarge, Detail: "page exceeds " + strconv.Itoa(ee.Limit) + " bytes"}
	case browser.Timeout:
		return core.Error{Kind: core.Upstream, Detail: "page fetch timed out after " + strconv.FormatUint(ee.Seconds, 10) + "s"}
	case browser.Navigation:
		return core.Error{Kind: core.Upstream, Detail: "navigation failed: " + ee.Message}
	default:
		return core.Error{Kind: core.Upstream, Detail: "browser engine unavailable: " + ee.Message}
	}
}
func jsonBody(w http.ResponseWriter, r *http.Request, name string, fields ...httpjson.Field) (map[string]json.RawMessage, bool) {
	return httpjson.Decode(w, r, httpjson.Schema{Name: name, Fields: fields})
}
func required(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Required: true}
}
func optional(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Nullable: true}
}
func defaultOptional(name string) httpjson.Field { f := optional(name); f.Default = true; return f }
func defaultString(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Default: true}
}
func stringValue(m map[string]json.RawMessage, key string) string {
	if p := httpjson.StringField(m, key); p != nil {
		return *p
	}
	return ""
}
func query(w http.ResponseWriter, r *http.Request, known, required []string) (map[string]string, bool) {
	result := map[string]string{}
	for _, part := range strings.Split(r.URL.RawQuery, "&") {
		key, value, _ := strings.Cut(part, "=")
		key = formDecode(key)
		found := false
		for _, k := range known {
			if k == key {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		if _, exists := result[key]; exists {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
			return nil, false
		}
		result[key] = formDecode(value)
	}
	for _, k := range required {
		if _, ok := result[k]; !ok {
			httpjson.Text(w, 400, "Failed to deserialize query string: missing field `"+k+"`")
			return nil, false
		}
	}
	return result, true
}

// form_urlencoded preserves invalid percent escapes, decodes '+' first, and
// uses Rust's lossy UTF-8 behavior. net/url.ParseQuery would reject these.
func formDecode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			b.WriteByte(' ')
		} else if s[i] == '%' && i+2 < len(s) {
			v, e := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if e == nil {
				b.WriteByte(byte(v))
				i += 2
			} else {
				b.WriteByte(s[i])
			}
		} else {
			b.WriteByte(s[i])
		}
	}
	return rustutf8.Lossy([]byte(b.String()))
}
func fresh(s string) bool { return s == "1" || s == "true" }
func (h *Handler) dispatch(w http.ResponseWriter, r *http.Request, a auth.Context, action string, p map[string]string) {
	ctx := r.Context()
	wid, id := p["wid"], p["id"]
	switch action {
	case "tabs.list":
		if !h.workspace(w, r, a, wid, auth.Viewer) {
			return
		}
		v, e := h.tabs.List(ctx, wid)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, v)
	case "tabs.create":
		m, ok := jsonBody(w, r, "CreateTabReq", required("url"))
		if !ok {
			return
		}
		if !h.workspace(w, r, a, wid, auth.Editor) {
			return
		}
		raw := stringValue(m, "url")
		if e := browser.ValidateTabURL(raw); e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.tabs.Create(ctx, browser.NewTab{WorkspaceID: wid, URL: strings.TrimSpace(raw)})
		if e != nil {
			problem(w, r, e)
			return
		}
		h.tabEvent(v)
		write(w, r, 200, v)
	case "tabs.patch":
		h.patchTab(w, r, a, id)
	case "tabs.delete":
		v, ok, e := h.tabs.Get(ctx, id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if !ok {
			problem(w, r, core.Error{Kind: core.NotFound, Detail: "browser tab " + id})
			return
		}
		if !h.workspace(w, r, a, v.WorkspaceID, auth.Editor) {
			return
		}
		if e = h.tabs.Delete(ctx, id); e != nil {
			problem(w, r, e)
			return
		}
		if h.o.Live != nil {
			_ = h.o.Live.CloseTab(ctx, id, "closed")
		}
		w.WriteHeader(204)
	case "page", "query":
		known, needed := []string{"url", "include_html", "fresh"}, []string{"url"}
		if action == "query" {
			known = []string{"url", "selector", "fresh"}
			needed = append(needed, "selector")
		}
		q, ok := query(w, r, known, needed)
		if !ok {
			return
		}
		if !h.workspace(w, r, a, wid, auth.Editor) {
			return
		}
		if action == "query" {
			if e := browser.CheckQuerySelector(ctx, h.o.Parser, q["selector"]); e != nil {
				problem(w, r, e)
				return
			}
		}
		if e := h.o.Guard.CheckURL(ctx, q["url"]); e != nil {
			problem(w, r, invalid(e.Error()))
			return
		}
		if action == "page" {
			v, e := h.o.Reader.PageShared(ctx, wid, q["url"], fresh(q["fresh"]))
			if e != nil {
				problem(w, r, engineError(e))
				return
			}
			markup := v.HTML
			if q["include_html"] == "0" || q["include_html"] == "false" {
				markup = ""
			}
			write(w, r, 200, struct {
				URL      string `json:"url"`
				Title    string `json:"title"`
				Markdown string `json:"markdown"`
				HTML     string `json:"html"`
				Engine   string `json:"engine"`
				Degraded bool   `json:"degraded"`
			}{v.URL, v.Title, v.Markdown, markup, v.Engine, v.Degraded})
		} else {
			v, e := h.o.Reader.QueryShared(ctx, wid, q["url"], q["selector"], fresh(q["fresh"]))
			if e != nil {
				problem(w, r, engineError(e))
				return
			}
			if v == nil {
				v = []browser.MatchedNode{}
			}
			write(w, r, 200, struct {
				Matches []browser.MatchedNode `json:"matches"`
			}{v})
		}
	case "marks.list":
		q, ok := query(w, r, []string{"url"}, nil)
		if !ok {
			return
		}
		if !h.workspace(w, r, a, wid, auth.Viewer) {
			return
		}
		var v []browser.Annotation
		var e error
		if raw, has := q["url"]; has {
			v, e = h.marks.ListForURL(ctx, wid, raw)
		} else {
			v, e = h.marks.List(ctx, wid)
		}
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, v)
	case "marks.create":
		h.createMark(w, r, a, wid)
	case "marks.patch", "marks.delete":
		var m map[string]json.RawMessage
		if action == "marks.patch" {
			var ok bool
			m, ok = jsonBody(w, r, "PatchAnnotationReq", required("comment"))
			if !ok {
				return
			}
		}
		v, ok, e := h.marks.Get(ctx, id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if !ok {
			problem(w, r, core.Error{Kind: core.NotFound, Detail: "browser annotation " + id})
			return
		}
		if !h.workspace(w, r, a, v.WorkspaceID, auth.Editor) {
			return
		}
		if action == "marks.delete" {
			if e = h.marks.Delete(ctx, id); e != nil {
				problem(w, r, e)
				return
			}
			w.WriteHeader(204)
			return
		}
		if e = h.marks.UpdateComment(ctx, id, stringValue(m, "comment")); e != nil {
			problem(w, r, e)
			return
		}
		v, ok, e = h.marks.Get(ctx, id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if !ok {
			problem(w, r, core.Error{Kind: core.NotFound, Detail: "browser annotation " + id})
			return
		}
		write(w, r, 200, v)
	case "creds.list":
		if !h.workspace(w, r, a, wid, auth.Editor) {
			return
		}
		v, e := h.creds.List(ctx, wid)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, v)
	case "creds.create":
		m, ok := jsonBody(w, r, "CreateCredentialReq", required("domain"), required("username"), required("password"), httpjson.Field{Name: "allow_agent_use", Kind: httpjson.Bool, Default: true}, defaultString("notes"))
		if !ok {
			return
		}
		if !h.workspace(w, r, a, wid, auth.Editor) {
			return
		}
		req := browser.CreateCredentialRequest{Domain: stringValue(m, "domain"), Username: stringValue(m, "username"), Password: stringValue(m, "password"), Notes: stringValue(m, "notes")}
		if b := httpjson.BoolField(m, "allow_agent_use"); b != nil {
			req.AllowAgentUse = *b
		}
		v, e := h.credentials.Create(ctx, wid, req)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, v)
	case "creds.patch", "creds.delete", "creds.reveal":
		h.credentialByID(w, r, a, id, action)
	}
}
func (h *Handler) tabEvent(v browser.Tab) {
	raw, _ := json.Marshal(v)
	_, _ = h.o.Events.Publish(events.BrowserTabUpdated{WorkspaceID: v.WorkspaceID, Tab: raw})
}
func (h *Handler) patchTab(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	m, ok := jsonBody(w, r, "PatchTabReq", optional("url"), optional("title"), optional("mode"))
	if !ok {
		return
	}
	ctx := r.Context()
	v, ok, e := h.tabs.Get(ctx, id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if !ok {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "browser tab " + id})
		return
	}
	if !h.workspace(w, r, a, v.WorkspaceID, auth.Editor) {
		return
	}
	mode := httpjson.StringField(m, "mode")
	effective := v.Mode
	if mode != nil {
		if *mode != "reader" && *mode != "live" {
			problem(w, r, invalid("unknown browser tab mode "+rustdebug.Quote(*mode)+` (expected "reader" or "live")`))
			return
		}
		effective = *mode
	}
	rawURL := httpjson.StringField(m, "url")
	targetURL, targetTitle := v.URL, v.Title
	if rawURL != nil {
		targetURL = strings.TrimSpace(*rawURL)
		if e = browser.ValidateTabURL(targetURL); e != nil {
			problem(w, r, e)
			return
		}
		if effective == "reader" {
			if e = h.o.Guard.CheckURL(ctx, targetURL); e != nil {
				problem(w, r, invalid(e.Error()))
				return
			}
		}
	}
	plan := h.planTabPatch(ctx, TabPatchFacts{
		Mode: effective, CurrentTitle: v.Title, Navigate: rawURL != nil,
		Title: httpjson.StringField(m, "title"),
	})
	if plan.FetchReaderTitle {
		page, e := h.o.Reader.PageShared(ctx, v.WorkspaceID, targetURL, false)
		if e != nil {
			problem(w, r, engineError(e))
			return
		}
		targetTitle = page.Title
	} else if plan.Title != nil {
		targetTitle = *plan.Title
	}
	nav := rawURL != nil || plan.Title != nil
	if mode != nil {
		if e = h.tabs.SetMode(ctx, id, *mode); e != nil {
			problem(w, r, e)
			return
		}
	}
	if nav {
		if e = h.tabs.UpdateNav(ctx, id, targetURL, targetTitle); e != nil {
			problem(w, r, e)
			return
		}
	}
	v, ok, e = h.tabs.Get(ctx, id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if !ok {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "browser tab " + id})
		return
	}
	h.tabEvent(v)
	write(w, r, 200, v)
}
func (h *Handler) createMark(w http.ResponseWriter, r *http.Request, a auth.Context, wid string) {
	m, ok := jsonBody(w, r, "CreateAnnotationReq", required("url"), required("selector"), defaultString("excerpt"), defaultString("text"), defaultString("comment"), defaultOptional("color"), defaultOptional("tab_id"))
	if !ok {
		return
	}
	if !h.workspace(w, r, a, wid, auth.Editor) {
		return
	}
	raw, selector := stringValue(m, "url"), stringValue(m, "selector")
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(selector) == "" {
		problem(w, r, invalid("url and selector are required"))
		return
	}
	if utf8.RuneCountInString(selector) > browser.SelectorMaxChars {
		problem(w, r, invalid("selector too long (max 512 chars)"))
		return
	}
	tab := httpjson.StringField(m, "tab_id")
	if tab != nil {
		v, ok, e := h.tabs.Get(r.Context(), *tab)
		if e != nil {
			problem(w, r, e)
			return
		}
		if !ok || v.WorkspaceID != wid {
			problem(w, r, core.Error{Kind: core.NotFound, Detail: "browser tab " + *tab})
			return
		}
	}
	color := "yellow"
	if s := httpjson.StringField(m, "color"); s != nil {
		color = *s
	}
	v, e := h.marks.Create(r.Context(), browser.NewAnnotation{WorkspaceID: wid, TabID: tab, URL: raw, Selector: selector, Excerpt: stringValue(m, "excerpt"), Text: stringValue(m, "text"), Comment: stringValue(m, "comment"), Color: color})
	if e != nil {
		problem(w, r, e)
		return
	}
	payload, _ := json.Marshal(v)
	_, _ = h.o.Events.Publish(events.BrowserAnnotationAdded{WorkspaceID: wid, Annotation: payload})
	write(w, r, 200, v)
}
func (h *Handler) credentialByID(w http.ResponseWriter, r *http.Request, a auth.Context, id, action string) {
	var m map[string]json.RawMessage
	var ok bool
	switch action {
	case "creds.patch":
		m, ok = jsonBody(w, r, "PatchCredentialReq", defaultOptional("username"), httpjson.Field{Name: "allow_agent_use", Kind: httpjson.Bool, Nullable: true, Default: true}, defaultOptional("notes"), defaultOptional("password"))
		if !ok {
			return
		}
	case "creds.reveal":
		m, ok = jsonBody(w, r, "RevealCredentialReq", httpjson.Field{Name: "confirm", Kind: httpjson.Bool, Default: true})
		if !ok {
			return
		}
	}
	v, found, e := h.creds.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if !found {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "browser credential " + id})
		return
	}
	if !h.workspace(w, r, a, v.WorkspaceID, auth.Editor) {
		return
	}
	switch action {
	case "creds.patch":
		v, e = h.credentials.Update(r.Context(), id, browser.PatchCredentialRequest{Username: httpjson.StringField(m, "username"), AllowAgentUse: httpjson.BoolField(m, "allow_agent_use"), Notes: httpjson.StringField(m, "notes"), Password: httpjson.StringField(m, "password")})
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, v)
	case "creds.delete":
		if e = h.credentials.Delete(r.Context(), id); e != nil {
			problem(w, r, e)
			return
		}
		w.WriteHeader(204)
	case "creds.reveal":
		confirm := httpjson.BoolField(m, "confirm")
		password, e := h.credentials.Reveal(r.Context(), id, confirm != nil && *confirm)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, struct {
			Password string `json:"password"`
		}{password})
	}
}
