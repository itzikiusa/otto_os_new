// Package brokershttp owns the authenticated Message Brokers REST boundary.
package brokershttp

import (
	"errors"
	"net/http"
	"net/url"
	"otto/internal/telemetryrequest"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/brokers"
	"otto/internal/brokersrepo"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"otto/internal/state"
)

type Options struct {
	Service *brokers.Service
	// A nil Store retains the source check-only context's root-only global gate.
	Store   *state.Store
	Roles   access.WorkspaceRoleChecker
	Resolve func(*http.Request) (auth.Context, error)
	// Guard is the host managed/MCP/feature authorization policy for the matched route.
	Guard func(*http.Request, auth.Context, string) error
}
type route struct {
	method, pattern string
	handle          func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)
}
type Handler struct {
	o      Options
	grants *access.GrantsRepo
	routes []route
}

func New(o Options) (*Handler, error) {
	if o.Service == nil || o.Roles == nil || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("brokershttp requires service, roles, authentication and request guard")
	}
	h := &Handler{o: o}
	if o.Store != nil {
		h.grants = access.NewGrantsRepo(o.Store)
	}
	h.register()
	sort.SliceStable(h.routes, func(i, j int) bool {
		a, b := strings.Split(h.routes[i].pattern, "/"), strings.Split(h.routes[j].pattern, "/")
		for k := 0; k < len(a) && k < len(b); k++ {
			x, y := strings.HasPrefix(a[k], "{"), strings.HasPrefix(b[k], "{")
			if x != y {
				return !x
			}
		}
		return false
	})
	return h, nil
}
func (h *Handler) add(method, path string, handle func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)) {
	h.routes = append(h.routes, route{method, "/api/v1" + path, handle})
}
func match(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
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
			name := strings.Trim(s, "{}")
			if !utf8.ValidString(v) && p["_path_error"] == "" {
				p["_path_error"] = "Invalid URL: Invalid UTF-8 in `" + name + "`"
			}
			p[name] = v
		} else if s != got[i] {
			return nil, false
		}
	}
	return p, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, rt := range h.routes {
		if _, ok := match(rt.pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	allow := []string{}
	selected := ""
	for _, rt := range h.routes {
		p, ok := match(rt.pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		if selected == "" {
			selected = rt.pattern
		}
		if selected != rt.pattern {
			continue
		}
		telemetryrequest.SelectedRoute(r, rt.pattern)
		allow = append(allow, rt.method)
		if rt.method == "GET" {
			allow = append(allow, "HEAD")
		}
		if r.Method != rt.method && !(r.Method == "HEAD" && rt.method == "GET") {
			continue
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
			problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		if actor.Scope != nil {
			detail := "share token is scoped to a single session"
			if actor.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			problem(w, r, forbidden(detail))
			return
		}
		human := actor.ManagedSessionID == nil && actor.MCPSessionID == nil
		read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		if e = h.o.Guard(r, actor, rt.pattern); e != nil {
			problem(w, r, e)
			return
		}
		if r.Method == "HEAD" {
			w = headWriter{w}
		}
		if detail := p["_path_error"]; detail != "" {
			httpjson.Text(w, 400, detail)
			return
		}
		rt.handle(w, r, actor, p)
		return
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	http.NotFound(w, r)
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	raw, e := orderedjson.Marshal(value)
	if e != nil {
		http.Error(w, "internal: response serialization failed", 500)
		return
	}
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
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func invalid(s string) error   { return core.Error{Kind: core.Invalid, Detail: s} }
func decode(w http.ResponseWriter, r *http.Request, v brokers.WireValue) bool {
	_, ok := httpjson.DecodeField(w, r, brokers.WireField(v))
	return ok
}
func (h *Handler) authorize(r *http.Request, a auth.Context, id string, min auth.Role) (brokersrepo.BrokerClusterRow, error) {
	row, e := h.o.Service.GetRow(r.Context(), id)
	if e != nil {
		return row, e
	}
	if row.WorkspaceID != nil {
		return row, h.o.Roles.Check(r.Context(), a.EffectiveUser, *row.WorkspaceID, min)
	}
	if h.grants != nil {
		need := access.CapabilityForRole(min)
		return row, h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Database, need, "global broker clusters need the Database '"+need.String()+"' grant")
	}
	if !a.EffectiveUser.IsRoot {
		return row, forbidden("global broker clusters are managed by root")
	}
	return row, nil
}
func guard(row brokersrepo.BrokerClusterRow, confirmed bool) error {
	if !confirmed && (row.ReadOnly || row.Environment == "prod") {
		why := "production"
		if row.ReadOnly {
			why = "read-only"
		}
		return forbidden("cluster '" + row.Name + "' is " + why + "; set confirm=true to proceed")
	}
	return nil
}
func respond[T any](w http.ResponseWriter, r *http.Request, status int, v T, e error) {
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, status, v)
}

// serde_urlencoded uses form decoding (including lossy invalid UTF-8), then
// a strict bool visitor. Unknown keys are ignored; known duplicates reject.
func queryBool(w http.ResponseWriter, r *http.Request, name string) (bool, bool) {
	seen := false
	value := false
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		parts := strings.SplitN(pair, "=", 2)
		key := formDecode(parts[0])
		if key != name {
			continue
		}
		raw := ""
		if len(parts) > 1 {
			raw = formDecode(parts[1])
		}
		if seen {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+name+"`")
			return false, false
		}
		seen = true
		if raw != "true" && raw != "false" {
			httpjson.Text(w, 400, "Failed to deserialize query string: provided string was not `true` or `false`")
			return false, false
		}
		value = raw == "true"
	}
	return value, true
}
func formDecode(s string) string {
	b := make([]byte, 0, len(s))
	hex := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		}
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			b = append(b, ' ')
		} else if s[i] == '%' && i+2 < len(s) {
			a, x := hex(s[i+1])
			c, y := hex(s[i+2])
			if x && y {
				b = append(b, a<<4|c)
				i += 2
			} else {
				b = append(b, s[i])
			}
		} else {
			b = append(b, s[i])
		}
	}
	return rustutf8.Lossy(b)
}
