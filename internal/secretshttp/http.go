// Package secretshttp implements the three source admin secret-store routes.
// The host supplies authentication and audit persistence; no global or default
// profile is discovered, and test fixtures can inject a managed store.
package secretshttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/secrets"
	"reflect"
	"strconv"
)

type ManagedStore interface {
	Status() secrets.Status
	MigrateToEncrypted() (secrets.RuntimeMigrationReport, error)
	ResetStore() (string, error)
}
type AuditEntry struct {
	UserID     string
	RealUserID string
	Action     string
	Detail     any
}
type Options struct {
	// Resolve authenticates the request and supplies the resolved real/effective
	// identities and credential ceilings. It must not trust client assertions.
	Resolve func(*http.Request) (auth.Context, error)
	// Control is evaluated per authorized request so managed-store registration
	// and mode changes remain visible. nil means source-equivalent404.
	Control func() ManagedStore
	// Audit is best effort in the host, matching ServerCtx.audit. Attempted
	// operations produce success/failure entries; confirmation/auth failures do not.
	Audit func(context.Context, AuditEntry)
}
type handler struct{ o Options }

func New(o Options) (http.Handler, error) {
	if o.Resolve == nil {
		return nil, errors.New("secrets HTTP requires an authentication resolver")
	}
	return &handler{o: o}, nil
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	statusRoute := path == "/api/v1/admin/secrets/status"
	secureRoute := path == "/api/v1/admin/secrets/secure"
	resetRoute := path == "/api/v1/admin/secrets/reset-store"
	if !statusRoute && !secureRoute && !resetRoute {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	allowed := r.Method == http.MethodPost
	if statusRoute {
		allowed = r.Method == http.MethodGet || r.Method == http.MethodHead
	}
	if !allowed {
		if statusRoute {
			w.Header().Set("Allow", "GET,HEAD")
		} else {
			w.Header().Set("Allow", "POST")
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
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
	// Axum extracts Json<SecureSecretsReq> before invoking the handler's root
	// and human checks. Host credential-class authorization still runs in Resolve.
	confirm := false
	if !statusRoute {
		var ok bool
		confirm, ok = decodeConfirm(w, r)
		if !ok {
			return
		}
	}
	if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
		problem(w, r, auth.RootRefusal(r.Context()))
		return
	}
	if a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPOnly || a.Scope != nil {
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: "a person signed in to Otto must do this — an agent session's, MCP or share credential cannot"})
		return
	}
	if !statusRoute {
		if !confirm {
			detail := "securing secrets requires an explicit confirm: true"
			if resetRoute {
				detail = "resetting the secret store requires an explicit confirm: true"
			}
			problem(w, r, core.Error{Kind: core.Invalid, Detail: detail})
			return
		}
	}
	var c ManagedStore
	if h.o.Control != nil {
		c = h.o.Control()
	}
	if c == nil || (reflect.ValueOf(c).Kind() == reflect.Ptr && reflect.ValueOf(c).IsNil()) {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "this daemon has no managed secret store"})
		return
	}
	if statusRoute {
		write(w, r, 200, c.Status())
		return
	}
	action := "secrets.secure"
	var body, detail any
	if secureRoute {
		var report secrets.RuntimeMigrationReport
		report, e = c.MigrateToEncrypted()
		body = report
		detail = report
	} else {
		action = "secrets.reset_store"
		var aside string
		aside, e = c.ResetStore()
		var result *string
		if aside != "" && e == nil {
			result = &aside
		}
		body = struct {
			SetAside *string `json:"set_aside"`
		}{result}
		detail = body
	}
	if e != nil {
		action += "_failed"
		detail = map[string]string{"error": domainError(e).Error()}
	}
	if h.o.Audit != nil {
		h.o.Audit(r.Context(), AuditEntry{UserID: a.EffectiveUser.ID, RealUserID: a.RealUser.ID, Action: action, Detail: detail})
	}
	if e != nil {
		problem(w, r, domainError(e))
		return
	}
	write(w, r, 200, body)
}
func domainError(e error) error {
	var domain core.Error
	var pointer *core.Error
	if errors.As(e, &domain) || (errors.As(e, &pointer) && pointer != nil) {
		return e
	}
	kind := core.Internal
	switch {
	case errors.Is(e, secrets.ErrLocked):
		kind = core.Upstream
	case errors.Is(e, secrets.ErrMissing), errors.Is(e, secrets.ErrConflict):
		kind = core.Conflict
	case errors.Is(e, secrets.ErrInvalid):
		kind = core.Invalid
	}
	return core.Error{Kind: kind, Detail: e.Error()}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	b, e := json.Marshal(v)
	if e != nil {
		status = 500
		b = []byte(`{"code":"internal","message":"internal: response serialization failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == "HEAD" {
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	}
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}

// The shared source schema owns Axum extraction and Serde field semantics.
var secureSchema = httpjson.Schema{Name: "SecureSecretsReq", Fields: []httpjson.Field{{Name: "confirm", Kind: httpjson.Bool, Default: true}}}

func decodeConfirm(w http.ResponseWriter, r *http.Request) (bool, bool) {
	fields, ok := httpjson.Decode(w, r, secureSchema)
	if !ok {
		return false, false
	}
	confirm := httpjson.BoolField(fields, "confirm")
	return confirm != nil && *confirm, true
}
