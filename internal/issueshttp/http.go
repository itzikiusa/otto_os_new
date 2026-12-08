// Package issueshttp owns the authenticated issue-tracker HTTP boundary.
package issueshttp

import (
	"bytes"
	"encoding/json"
	"errors"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/issues"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	// Clients optionally scopes HTTP transports to the host lifecycle. Nil keeps source global pooling.
	Clients *issues.ClientPool
	Store   *state.Store
	Repo    *issues.Repository
	Secrets secrets.SecretStore
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type Handler struct {
	o      Options
	grants *access.GrantsRepo
	routes []route
}
type route struct {
	method, pattern string
	handle          func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)
}

func New(o Options) (*Handler, error) {
	if o.Store == nil || o.Repo == nil || o.Secrets == nil || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("issueshttp requires state, repository, secret store, authentication and request guard")
	}
	h := &Handler{o: o, grants: access.NewGrantsRepo(o.Store)}
	h.registerAccounts()
	h.registerProviders()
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
			if !utf8.ValidString(v) && p["_path_error"] == "" {
				p["_path_error"] = "Invalid URL: Invalid UTF-8 in `" + strings.Trim(s, "{}") + "`"
			}
			p[strings.Trim(s, "{}")] = v
		} else if s != got[i] {
			return nil, false
		}
	}
	return p, true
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
	var allow []string
	selectedPattern := ""
	for _, rt := range h.routes {
		params, ok := match(rt.pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		if selectedPattern == "" {
			selectedPattern = rt.pattern
		}
		if rt.pattern != selectedPattern {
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
		need := access.Edit
		if read {
			need = access.View
		}
		if e = h.grants.CheckGlobal(r.Context(), actor.EffectiveUser, access.Issues, need, "requires issues:"+need.String()); e != nil {
			problem(w, r, e)
			return
		}
		if r.Method == "HEAD" {
			w = headWriter{w}
		}
		if detail := params["_path_error"]; detail != "" {
			httpjson.Text(w, 400, detail)
			return
		}
		rt.handle(w, r, actor, params)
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
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(value); err != nil {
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
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func invalid(s string) error   { return core.Error{Kind: core.Invalid, Detail: s} }
func (h *Handler) authorizedAccount(r *http.Request, id string, a auth.Context) (issues.IssueAccount, error) {
	account, e := h.o.Repo.GetAccount(r.Context(), id)
	if e != nil {
		return account, e
	}
	return account, auth.AuthorizeOwner(account, a.EffectiveUser)
}
func credentialOrigin(base string) (string, bool) {
	u, e := whatwg.Parse(strings.TrimSpace(base))
	if e != nil || u.Hostname() == "" {
		return "", false
	}
	port := u.Port()
	scheme := strings.TrimSuffix(u.Protocol(), ":")
	if port == "" {
		switch scheme {
		case "http", "ws":
			port = "80"
		case "https", "wss":
			port = "443"
		case "ftp":
			port = "21"
		}
	}
	return scheme + "\x00" + strings.ToLower(u.Hostname()) + "\x00" + port, true
}
func requireTokenForHostChange(current, next string, token *string) error {
	fresh := token != nil && strings.TrimSpace(*token) != ""
	a, okA := credentialOrigin(current)
	b, okB := credentialOrigin(next)
	moved := a != b
	if !okA || !okB {
		moved = strings.TrimSpace(current) != strings.TrimSpace(next)
	}
	if moved && !fresh {
		return invalid("changing the account's host requires a new token — the stored token is only ever sent to the host it was saved for")
	}
	return nil
}
func wantsMeta(params map[string]string) bool {
	return params["meta"] == "1" || params["meta"] == "true"
}
func listing(items any, truncated, meta bool) any {
	if meta {
		return map[string]any{"items": items, "truncated": truncated}
	}
	return items
}
func (h *Handler) registerAccounts() {
	h.add("GET", "/issue/accounts", h.listAccounts)
	h.add("POST", "/issue/accounts", h.createAccount)
	h.add("PATCH", "/issue/accounts/{id}", h.updateAccount)
	h.add("DELETE", "/issue/accounts/{id}", h.deleteAccount)
}
func (h *Handler) listAccounts(w http.ResponseWriter, r *http.Request, a auth.Context, _ map[string]string) {
	accounts, e := h.o.Repo.ListAccounts(r.Context(), a.EffectiveUser.ID)
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, accounts)
}
func (h *Handler) createAccount(w http.ResponseWriter, r *http.Request, a auth.Context, _ map[string]string) {
	fields, ok := httpjson.Decode(w, r, issues.CreateAccountRequestSchema())
	if !ok {
		return
	}
	var req issues.CreateIssueAccountReq
	for _, v := range []struct {
		name string
		dst  any
	}{{"provider", &req.Provider}, {"label", &req.Label}, {"email", &req.Email}, {"base_url", &req.BaseURL}, {"token", &req.Token}, {"token_expires_at", &req.TokenExpiresAt}} {
		if b, exists := fields[v.name]; exists {
			if e := json.Unmarshal(b, v.dst); e != nil {
				problem(w, r, invalid(e.Error()))
				return
			}
		}
	}
	if strings.TrimSpace(req.Token) == "" {
		problem(w, r, invalid("token must not be empty"))
		return
	}
	if req.Provider == issues.Jira {
		if strings.TrimSpace(req.Email) == "" {
			problem(w, r, invalid("email must not be empty"))
			return
		}
		if strings.TrimSpace(req.BaseURL) == "" {
			problem(w, r, invalid("base_url must not be empty"))
			return
		}
	} else if strings.TrimSpace(req.BaseURL) == "" {
		req.BaseURL = "https://linear.app"
	}
	ref := "issueacct-" + core.NewID()
	if e := h.o.Secrets.Put(ref, req.Token); e != nil {
		problem(w, r, e)
		return
	}
	account, e := h.o.Repo.CreateAccount(r.Context(), issues.NewIssueAccount{UserID: a.EffectiveUser.ID, Provider: req.Provider, Label: req.Label, Email: req.Email, TokenRef: ref, BaseURL: req.BaseURL, TokenExpiresAt: req.TokenExpiresAt})
	if e != nil {
		_ = h.o.Secrets.Delete(ref)
		problem(w, r, e)
		return
	}
	write(w, r, 200, account)
}
func (h *Handler) updateAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	fields, ok := httpjson.Decode(w, r, issues.UpdateAccountRequestSchema())
	if !ok {
		return
	}
	account, e := h.authorizedAccount(r, p["id"], a)
	if e != nil {
		problem(w, r, e)
		return
	}
	label, email, base := account.Label, account.Email, account.BaseURL
	for _, v := range []struct {
		name string
		dst  *string
	}{{"label", &label}, {"email", &email}, {"base_url", &base}} {
		if value := httpjson.StringField(fields, v.name); value != nil {
			*v.dst = *value
		}
	}
	token := httpjson.StringField(fields, "token")
	if e := requireTokenForHostChange(account.BaseURL, base, token); e != nil {
		problem(w, r, e)
		return
	}
	ref := account.TokenRef
	if token != nil && *token != "" {
		ref = "issueacct-" + core.NewID()
		if e := h.o.Secrets.Put(ref, *token); e != nil {
			problem(w, r, e)
			return
		}
		_ = h.o.Secrets.Delete(account.TokenRef)
	}
	expiry := account.TokenExpiresAt
	if b, exists := fields["token_expires_at"]; exists {
		if e := json.Unmarshal(b, &expiry); e != nil {
			problem(w, r, invalid(e.Error()))
			return
		}
	}
	updated, e := h.o.Repo.UpdateAccount(r.Context(), account.ID, label, email, ref, base, expiry)
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, updated)
}
func (h *Handler) deleteAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	account, e := h.authorizedAccount(r, p["id"], a)
	if e != nil {
		problem(w, r, e)
		return
	}
	_ = h.o.Secrets.Delete(account.TokenRef)
	if e := h.o.Repo.DeleteAccount(r.Context(), account.ID); e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(204)
}
