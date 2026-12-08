// Package namethemeshttp implements the authenticated per-user name-theme API.
package namethemeshttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/namethemesrepo"
	"otto/internal/sessions/names"
	"otto/internal/state"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Policy interface {
	Authorize(*http.Request, auth.Context, string) error
}
type Options struct {
	Repo    *namethemesrepo.NameThemesRepo
	Resolve func(*http.Request) (auth.Context, error)
	Policy  Policy
}
type handler struct{ o Options }

func New(o Options) (http.Handler, error) {
	if o.Repo == nil || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("namethemeshttp: repository, authentication and policy are required")
	}
	return &handler{o}, nil
}

type RequestGuard func(*http.Request, auth.Context, string) error
type sharedPolicy struct {
	grants *access.GrantsRepo
	guard  RequestGuard
}

func NewPolicy(s *state.Store, guard RequestGuard) Policy {
	if s == nil || guard == nil {
		return nil
	}
	return &sharedPolicy{access.NewGrantsRepo(s), guard}
}
func knownTemplate(s string) bool {
	return s == "/api/v1/name-themes" || s == "/api/v1/name-themes/active" || s == "/api/v1/name-themes/{id}"
}
func (p *sharedPolicy) Authorize(r *http.Request, a auth.Context, t string) error {
	if !knownTemplate(t) {
		return core.Error{Kind: core.Forbidden, Detail: "route not permitted"}
	}
	if e := p.guard(r, a, t); e != nil {
		return e
	}
	need := access.Edit
	if r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" {
		need = access.View
	}
	return p.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
}

type ThemeInfo struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"`
	Capacity int      `json:"capacity"`
	Sample   []string `json:"sample"`
}
type ThemesResponse struct {
	Themes []ThemeInfo `json:"themes"`
	Active string      `json:"active"`
}
type CustomThemeResponse struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Names []string `json:"names"`
}

var customSchema = httpjson.Schema{Name: "CreateNameThemeReq", Fields: []httpjson.Field{{Name: "label", Kind: httpjson.String, Required: true}, {Name: "names", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.String}}}}
var activeSchema = httpjson.Schema{Name: "SetActiveThemeReq", Fields: []httpjson.Field{{Name: "theme_id", Kind: httpjson.String, Required: true}}}

func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(value); e != nil {
		http.Error(w, "internal: response serialization failed", 500)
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
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}

type headResponse struct{ http.ResponseWriter }

func (w headResponse) Write(raw []byte) (int, error) { return len(raw), nil }
func (h *handler) admit(w http.ResponseWriter, r *http.Request, t string) (auth.Context, bool) {
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return a, false
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return a, false
	}
	if a.MCPOnly {
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"})
		return a, false
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: detail})
		return a, false
	}
	if e = h.o.Policy.Authorize(r, a, t); e != nil {
		problem(w, r, e)
		return a, false
	}
	return a, true
}
func (h *handler) response(r *http.Request, user string) (ThemesResponse, error) {
	out := ThemesResponse{Themes: []ThemeInfo{}, Active: names.DefaultTheme}
	for _, b := range names.BuiltinThemeInfos() {
		out.Themes = append(out.Themes, ThemeInfo{b.ID, b.Label, "builtin", b.Capacity, b.Sample})
	}
	custom, e := h.o.Repo.ListForOwner(r.Context(), user)
	if e != nil {
		return out, e
	}
	for _, c := range custom {
		sample := []string{}
		capacity := 0
		for _, n := range c.Names {
			if strings.TrimSpace(n) != "" {
				capacity++
				if len(sample) < 6 {
					sample = append(sample, n)
				}
			}
		}
		out.Themes = append(out.Themes, ThemeInfo{c.ID, c.Label, "custom", capacity, sample})
	}
	active, e := h.o.Repo.Active(r.Context(), user)
	if e != nil {
		return out, e
	}
	if active != nil {
		out.Active = *active
	}
	return out, nil
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	path := r.URL.EscapedPath()
	base := "/api/v1/name-themes"
	template, rawID, kind, allow := "", "", "", ""
	switch {
	case path == base:
		template = base
		kind = "list"
		allow = "GET,HEAD,POST"
	case path == base+"/active":
		template = base + "/active"
		kind = "active"
		allow = "PUT"
	case strings.HasPrefix(path, base+"/") && !strings.Contains(strings.TrimPrefix(path, base+"/"), "/") && len(path) > len(base)+1:
		template = base + "/{id}"
		rawID = strings.TrimPrefix(path, base+"/")
		kind = "item"
		allow = "PUT,DELETE"
	default:
		w.WriteHeader(404)
		return
	}
	allowed := kind == "list" && (r.Method == "GET" || r.Method == "HEAD" || r.Method == "POST") || kind == "active" && r.Method == "PUT" || kind == "item" && (r.Method == "PUT" || r.Method == "DELETE")
	if !allowed {
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	a, ok := h.admit(w, r, template)
	if !ok {
		return
	}
	id := ""
	if rawID != "" {
		var e error
		id, e = url.PathUnescape(rawID)
		if e != nil || !utf8.ValidString(id) {
			httpjson.Text(w, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
			return
		}
	}
	user := a.EffectiveUser.ID
	if kind == "list" && (r.Method == "GET" || r.Method == "HEAD") {
		out, e := h.response(r, user)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, out)
		return
	}
	if kind == "active" {
		f, ok := httpjson.Decode(w, r, activeSchema)
		if !ok {
			return
		}
		id := strings.TrimSpace(*httpjson.StringField(f, "theme_id"))
		valid := id == names.ThemeNone || names.IsBuiltin(id)
		if !valid {
			custom, e := h.o.Repo.ListForOwner(r.Context(), user)
			if e != nil {
				problem(w, r, e)
				return
			}
			for _, c := range custom {
				if c.ID == id {
					valid = true
					break
				}
			}
		}
		if !valid {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "unknown theme '" + id + "'"})
			return
		}
		if e := h.o.Repo.SetActive(r.Context(), user, id); e != nil {
			problem(w, r, e)
			return
		}
		out, e := h.response(r, user)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, out)
		return
	}
	if r.Method == "DELETE" {
		if e := h.o.Repo.Delete(r.Context(), id, user); e != nil {
			problem(w, r, e)
			return
		}
		active, e := h.o.Repo.Active(r.Context(), user)
		if e != nil {
			problem(w, r, e)
			return
		}
		if active != nil && *active == id {
			if e := h.o.Repo.SetActive(r.Context(), user, names.ThemeNone); e != nil {
				problem(w, r, e)
				return
			}
		}
		w.WriteHeader(204)
		return
	}
	schema := customSchema
	if kind == "item" {
		schema.Name = "UpdateNameThemeReq"
	}
	f, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return
	}
	label := strings.TrimSpace(*httpjson.StringField(f, "label"))
	if label == "" {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "theme label is empty"})
		return
	}
	var list []string
	_ = json.Unmarshal(f["names"], &list)
	var theme namethemesrepo.CustomTheme
	var e error
	if kind == "list" {
		theme, e = h.o.Repo.Create(r.Context(), user, label, list)
	} else {
		theme, e = h.o.Repo.Update(r.Context(), id, user, label, list)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, CustomThemeResponse{theme.ID, theme.Label, theme.Names})
}
