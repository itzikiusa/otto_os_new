// Package authhttp ports the source auth HTTP boundary without daemon startup.
// Host trust, shared feature policy and email delivery are explicit seams; this
// package never selects a profile, starts a daemon, or discovers production secrets.
package authhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/rbac"
)

// AuditEntry matches the source append-only best-effort NewAuditEntry payload.
// Sink adapters are responsible for warning on persistence failures. Secrets
// must not appear in Detail, Target, or diagnostics.
type AuditEntry struct {
	UserID *string
	Action string
	Target *string
	Detail any
	IP     *string
}
type ClientIdentity struct {
	IP    netip.Addr
	Local bool
}

// Mailer resolves the SHARE OWNER's verified sender, including Keychain access,
// then delivers ONLY to the stored recipient. Return core.Invalid for missing
// verified sender; delivery failures map to core.Upstream. No fallback sender.
type Mailer interface {
	SendOTP(context.Context, string, string, string) error
}
type Options struct {
	Users          *identity.Repo
	Tokens         *auth.Repo
	HashPassword   func(string) (string, error)
	VerifyPassword func(context.Context, string, string) (bool, error)
	Audit          func(context.Context, AuditEntry)
	ResolveClient  func(*http.Request) ClientIdentity
	// Authorize is the daemon's shared feature/credential/read-only guard. Local
	// endpoint guards remain defense in depth. No configured policy means managed
	// agent writes requiring external read-only state are refused, not guessed.
	Authorize func(*http.Request, auth.Context) error
	Mailer    Mailer
	Limits    *Limits
}
type Handler struct {
	o            Options
	login, share *tally
	budget       *extendBudget
	dummyOnce    sync.Once
	dummy        string
	dummyErr     error
}

func New(o Options) (http.Handler, error) {
	if o.Users == nil || o.Tokens == nil || o.Audit == nil || o.ResolveClient == nil {
		return nil, errors.New("authhttp: repositories, audit sink and host-guard client resolver are required")
	}
	if o.HashPassword == nil {
		o.HashPassword = rbac.HashPassword
	}
	if o.VerifyPassword == nil {
		o.VerifyPassword = rbac.VerifyPasswordBounded
	}
	limits := o.Limits
	if limits == nil {
		limits = processLimits
	}
	return &Handler{o: o, login: limits.login, share: limits.share, budget: limits.budget}, nil
}
func ptr(s string) *string { return &s }
func human(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func problem(w http.ResponseWriter, e error) {
	status, body := core.AsProblem(e)
	jsonResponse(w, status, body)
}
func jsonResponse(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	encoded, _ := json.Marshal(body)
	w.Header().Set("Content-Length", strconv.Itoa(len(encoded)))
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}
func fail(w http.ResponseWriter, kind core.Kind, detail string) {
	problem(w, core.Error{Kind: kind, Detail: detail})
}
func retry(w http.ResponseWriter, status int, code, message string, wait time.Duration) {
	secs := int64(wait / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", fmt.Sprint(secs))
	jsonResponse(w, status, core.Problem{Code: code, Message: message})
}
func loginLocked(w http.ResponseWriter, wait time.Duration) {
	retry(w, 429, "too_many_requests", "too many failed login attempts; try again later", wait)
}
func busy(w http.ResponseWriter) {
	retry(w, 503, "busy", "too many sign-in checks in flight; try again in a moment", time.Second)
}

// Endpoint schemas preserve source field ordering and Option nullability while
// sharing Axum/Serde extraction with other HTTP boundary packages.
func decodeObject(w http.ResponseWriter, r *http.Request, required []string, optional []string) (map[string]json.RawMessage, bool) {
	name := "Request"
	switch r.URL.Path {
	case "/api/v1/onboarding/root":
		name = "OnboardRootReq"
	case "/api/v1/auth/login":
		name = "LoginReq"
	case "/api/v1/auth/tokens":
		name = "CreateApiTokenReq"
	case "/api/v1/users":
		name = "CreateUserReq"
	case "/api/v1/share/verify":
		name = "VerifyShareReq"
	case "/api/v1/share/extend":
		name = "ExtendShareReq"
	default:
		if strings.HasPrefix(r.URL.Path, "/api/v1/users/") {
			name = "UpdateUserReq"
		}
	}
	schema := httpjson.Schema{Name: name}
	for _, key := range required {
		schema.Fields = append(schema.Fields, httpjson.Field{Name: key, Kind: httpjson.String, Required: true})
	}
	for _, key := range optional {
		kind := httpjson.String
		if key == "disabled" {
			kind = httpjson.Bool
		}
		schema.Fields = append(schema.Fields, httpjson.Field{Name: key, Kind: kind, Nullable: true})
	}
	return httpjson.Decode(w, r, schema)
}
func stringField(_ http.ResponseWriter, v map[string]json.RawMessage, key string) (*string, bool) {
	return httpjson.StringField(v, key), true
}
func mustString(v map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(v[key], &s)
	return s
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	method := r.Method
	head := method == http.MethodHead
	if head {
		method = http.MethodGet
		w = &headWriter{ResponseWriter: w}
	}
	public := path == "/api/v1/onboarding/root" || path == "/api/v1/auth/login" || path == "/api/v1/share/verify" || path == "/api/v1/share/extend"
	// Match methods before authentication, as Axum's method router does.
	allowed := ""
	switch path {
	case "/api/v1/onboarding/root", "/api/v1/auth/login", "/api/v1/auth/logout", "/api/v1/share/verify", "/api/v1/share/extend":
		allowed = "POST"
	case "/api/v1/auth/me", "/api/v1/share/whoami":
		allowed = "GET,HEAD"
	case "/api/v1/auth/tokens":
		allowed = "GET,HEAD,POST"
	case "/api/v1/users":
		allowed = "GET,HEAD,POST"
	default:
		if strings.HasPrefix(path, "/api/v1/auth/tokens/") && singleSegment(strings.TrimPrefix(path, "/api/v1/auth/tokens/")) {
			allowed = "DELETE"
		} else if strings.HasPrefix(path, "/api/v1/users/") && singleSegment(strings.TrimPrefix(path, "/api/v1/users/")) {
			allowed = "PATCH,DELETE"
		}
	}
	if allowed == "" {
		jsonResponse(w, 404, core.Problem{Code: "not_found", Message: "no such route: " + path})
		return
	}
	matches := false
	for _, m := range strings.Split(allowed, ",") {
		if m == method {
			matches = true
		}
	}
	if !matches {
		w.Header().Set("Allow", allowed)
		w.WriteHeader(405)
		return
	}
	var a auth.Context
	var bearer string
	if !public {
		header := r.Header.Get("Authorization")
		if strings.HasPrefix(header, "Bearer ") || strings.HasPrefix(header, "bearer ") {
			bearer = header[7:]
		} else {
			fail(w, core.Unauthorized, "")
			return
		}
		var e error
		a, e = h.o.Tokens.Authenticate(r.Context(), bearer)
		if e != nil {
			problem(w, e)
			return
		}
		if a.MCPOnly {
			fail(w, core.Forbidden, "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
			return
		}
		if a.Scope != nil {
			if a.Scope.OTPPending {
				fail(w, core.Forbidden, "share requires email-OTP verification")
				return
			}
			if path != "/api/v1/share/whoami" || method != "GET" {
				fail(w, core.Forbidden, "share token is scoped to a single session")
				return
			}
		}
		r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human(a), RootWithheld: !human(a) && strings.HasPrefix(path, "/api/v1/users")}))
		if h.o.Authorize != nil {
			if e = h.o.Authorize(r, a); e != nil {
				problem(w, e)
				return
			}
		} else if !human(a) && method != "GET" {
			fail(w, core.Forbidden, "managed credential write requires the shared read-only route policy")
			return
		}
	}
	switch path {
	case "/api/v1/onboarding/root":
		h.onboard(w, r)
	case "/api/v1/auth/login":
		h.signIn(w, r)
	case "/api/v1/auth/logout":
		if e := h.o.Tokens.Revoke(r.Context(), bearer); e != nil {
			problem(w, e)
			return
		}
		w.WriteHeader(204)
	case "/api/v1/auth/me":
		jsonResponse(w, 200, map[string]any{"user": a.EffectiveUser, "real_user": a.RealUser, "impersonating": a.RealUser.ID != a.EffectiveUser.ID})
	case "/api/v1/auth/tokens":
		if method == "GET" {
			items, e := h.o.Tokens.ListAPITokens(r.Context(), a.EffectiveUser.ID)
			if e != nil {
				problem(w, e)
				return
			}
			jsonResponse(w, 200, items)
		} else {
			h.mint(w, r, a)
		}
	case "/api/v1/users":
		if method == "GET" {
			h.listUsers(w, r, a)
		} else {
			h.createUser(w, r, a)
		}
	case "/api/v1/share/verify":
		h.verifyShare(w, r)
	case "/api/v1/share/extend":
		h.extendShare(w, r)
	case "/api/v1/share/whoami":
		if a.Scope == nil {
			fail(w, core.Invalid, "not a share token")
			return
		}
		jsonResponse(w, 200, map[string]any{"session_id": a.Scope.SessionID, "role": a.Scope.Role})
	default:
		if strings.HasPrefix(path, "/api/v1/auth/tokens/") {
			id, ok := pathID(w, strings.TrimPrefix(path, "/api/v1/auth/tokens/"))
			if !ok {
				return
			}
			h.revoke(w, r, a, id)
		} else {
			id, ok := pathID(w, strings.TrimPrefix(path, "/api/v1/users/"))
			if !ok {
				return
			}
			h.updateUser(w, r, a, id, method == "DELETE")
		}
	}
}
func singleSegment(s string) bool { return s != "" && !strings.Contains(s, "/") }

type headWriter struct{ http.ResponseWriter }

func (w *headWriter) Write(p []byte) (int, error) { return len(p), nil }

func (h *Handler) onboard(w http.ResponseWriter, r *http.Request) {
	v, ok := decodeObject(w, r, []string{"password"}, []string{"display_name"})
	if !ok {
		return
	}
	display, ok := stringField(w, v, "display_name")
	if !ok {
		return
	}
	count, e := h.o.Users.Count(r.Context())
	if e != nil {
		problem(w, e)
		return
	}
	if count > 0 {
		fail(w, core.Conflict, "already onboarded")
		return
	}
	password := mustString(v, "password")
	if e = rbac.ValidatePassword(password); e != nil {
		problem(w, e)
		return
	}
	hash, e := h.o.HashPassword(password)
	if e != nil {
		problem(w, e)
		return
	}
	name := "Root"
	if display != nil && strings.TrimSpace(*display) != "" {
		name = *display
	}
	user, e := h.o.Users.CreateFirstRoot(r.Context(), "root", hash, name)
	if e != nil {
		problem(w, e)
		return
	}
	token, e := h.o.Tokens.Issue(r.Context(), user.ID)
	if e != nil {
		problem(w, e)
		return
	}
	jsonResponse(w, 200, map[string]any{"token": token, "user": user})
}
func (h *Handler) signIn(w http.ResponseWriter, r *http.Request) {
	v, ok := decodeObject(w, r, []string{"username", "password"}, nil)
	if !ok {
		return
	}
	username, password := mustString(v, "username"), mustString(v, "password")
	client := h.o.ResolveClient(r)
	pair, user, remote := pairKey(client.IP, username), userKey(username), clientKey(client.IP)
	gates := []string{pair}
	if !client.Local {
		gates = append(gates, user, remote)
	}
	if wait := h.login.locked(gates...); wait > 0 {
		loginLocked(w, wait)
		return
	}
	if !client.Local && h.login.full(gates...) {
		loginLocked(w, time.Minute)
		return
	}
	record, e := h.o.Users.GetByUsername(r.Context(), username)
	known := e == nil
	if e != nil {
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.NotFound {
			problem(w, e)
			return
		}
	}
	hash := record.PasswordHash
	if !known {
		h.dummyOnce.Do(func() { h.dummy, h.dummyErr = h.o.HashPassword(core.NewID()) })
		if h.dummyErr != nil {
			problem(w, h.dummyErr)
			return
		}
		hash = h.dummy
	}
	verified, e := h.o.VerifyPassword(r.Context(), password, hash)
	if errors.Is(e, rbac.ErrVerifySaturated) {
		busy(w)
		return
	}
	if e != nil && known {
		problem(w, e)
		return
	}
	ip := client.IP.String()
	if !known || record.User.Disabled || !verified {
		h.login.fail(pair, 5, known)
		h.login.fail(user, 5, known)
		if !client.Local {
			h.login.fail(remote, 20, false)
		}
		wait := h.login.locked(gates...)
		action := "login.failure"
		if wait > 0 {
			action = "login.lockout"
		}
		h.o.Audit(r.Context(), AuditEntry{Action: action, Target: ptr(username), IP: ptr(ip)})
		if wait > 0 {
			loginLocked(w, wait)
		} else {
			fail(w, core.Unauthorized, "")
		}
		return
	}
	token, e := h.o.Tokens.Issue(r.Context(), record.User.ID)
	if e != nil {
		problem(w, e)
		return
	}
	h.login.clear(pair, user)
	h.o.Audit(r.Context(), AuditEntry{UserID: ptr(record.User.ID), Action: "login.success", Target: ptr(username), IP: ptr(ip)})
	jsonResponse(w, 200, map[string]any{"token": token, "user": record.User})
}
func (h *Handler) mint(w http.ResponseWriter, r *http.Request, a auth.Context) {
	if a.RealUser.ID != a.EffectiveUser.ID {
		fail(w, core.Forbidden, "an impersonated session cannot mint API tokens")
		return
	}
	if !human(a) {
		fail(w, core.Forbidden, "an agent session or MCP credential cannot mint API tokens")
		return
	}
	v, ok := decodeObject(w, r, nil, []string{"label"})
	if !ok {
		return
	}
	label, ok := stringField(w, v, "label")
	if !ok {
		return
	}
	if label != nil {
		trimmed := strings.TrimSpace(*label)
		if trimmed == "" {
			label = nil
		} else {
			label = &trimmed
		}
	}
	token, info, e := h.o.Tokens.IssueAPIToken(r.Context(), a.EffectiveUser.ID, label)
	if e != nil {
		problem(w, e)
		return
	}
	var detail any
	if info.Label != nil {
		detail = map[string]string{"label": *info.Label}
	}
	h.o.Audit(r.Context(), AuditEntry{UserID: ptr(a.EffectiveUser.ID), Action: "token.mint", Target: ptr(info.ID), Detail: detail})
	jsonResponse(w, 200, map[string]any{"token": token, "info": info})
}
func (h *Handler) revoke(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	deleted, e := h.o.Tokens.RevokeAPIToken(r.Context(), a.EffectiveUser.ID, id)
	if e != nil {
		problem(w, e)
		return
	}
	if !deleted {
		fail(w, core.NotFound, "api token")
		return
	}
	h.o.Audit(r.Context(), AuditEntry{UserID: ptr(a.EffectiveUser.ID), Action: "token.revoke", Target: ptr(id)})
	w.WriteHeader(204)
}

func pathID(w http.ResponseWriter, raw string) (string, bool) {
	value, e := url.PathUnescape(raw)
	if e != nil || !utf8.ValidString(value) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
		return "", false
	}
	return value, true
}
