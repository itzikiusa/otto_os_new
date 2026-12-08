package sharemanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/orderedjson"
)

type HTTPOptions struct {
	Lifecycle context.Context
	Service   *Service
	Resolve   func(*http.Request) (auth.Context, error)
	// Guard applies the selected host's matched-route read-only policy. The leaf
	// owns its source credential classes, scope and feature/handler gates.
	Guard func(*http.Request, auth.Context, string) error
}
type HTTPHandler struct {
	o        HTTPOptions
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
}

func NewHTTP(o HTTPOptions) (*HTTPHandler, error) {
	if o.Lifecycle == nil || o.Service == nil || o.Resolve == nil || o.Guard == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "share HTTP requires lifecycle, actual service, authentication and matched-route guard"}
	}
	if e := o.Lifecycle.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(o.Lifecycle)
	return &HTTPHandler{o: o, ctx: ctx, cancel: cancel}, nil
}
func (h *HTTPHandler) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.closed = true
	h.cancel()
	h.mu.Unlock()
	h.requests.Wait()
}

type binding struct{ pattern, method, kind, id, param string }

var bindings = []binding{
	{pattern: "/api/v1/sessions/{id}/share", method: "POST", kind: "mint", param: "id"},
	{pattern: "/api/v1/sessions/{id}/shares", method: "GET", kind: "session", param: "id"},
	{pattern: "/api/v1/auth/shares", method: "GET", kind: "mine"},
	{pattern: "/api/v1/auth/shares/revoke-all", method: "POST", kind: "all"},
	{pattern: "/api/v1/auth/shares/{share_id}", method: "DELETE", kind: "revoke", param: "share_id"},
	{pattern: "/api/v1/security-posture", method: "GET", kind: "posture"},
	{pattern: "/api/v1/audit-log", method: "GET", kind: "audit"},
	{pattern: "/api/v1/email-sender", method: "GET", kind: "email-get"},
	{pattern: "/api/v1/email-sender", method: "PUT", kind: "email-set"},
	{pattern: "/api/v1/email-sender/verify", method: "POST", kind: "email-verify"},
}

type HTTPBinding struct{ Method, Pattern string }

func HTTPBindings() []HTTPBinding {
	out := make([]HTTPBinding, 0, len(bindings))
	for _, b := range bindings {
		out = append(out, HTTPBinding{b.method, b.pattern})
	}
	return out
}
func match(request *http.Request) (binding, bool) {
	parts := strings.Split(request.URL.EscapedPath(), "/")
	var first binding
	found := false
	for _, b := range bindings {
		want := strings.Split(b.pattern, "/")
		if len(want) != len(parts) {
			continue
		}
		yes := true
		for i, key := range want {
			if key == "{id}" || key == "{share_id}" {
				if parts[i] == "" {
					yes = false
				}
				b.id, _ = url.PathUnescape(parts[i])
			} else if key != parts[i] {
				yes = false
			}
		}
		if yes {
			if !found {
				first, found = b, true
			}
			if request.Method == b.method || request.Method == "HEAD" && b.method == "GET" {
				return b, true
			}
			// Preserve literal-route precedence over dynamic alternatives.
			if b.kind == "all" {
				return b, true
			}
		}
	}
	return first, found
}
func (h *HTTPHandler) Handles(r *http.Request) bool { _, ok := match(r); return ok }
func (h *HTTPHandler) AllowsMethod(r *http.Request) bool {
	b, ok := match(r)
	return ok && (r.Method == b.method || (r.Method == "HEAD" && b.method == "GET"))
}
func (h *HTTPHandler) begin(w http.ResponseWriter, r *http.Request) (*http.Request, func(), bool) {
	h.mu.Lock()
	if h.closed || h.ctx.Err() != nil {
		h.mu.Unlock()
		http.Error(w, "Share management is closed", 503)
		return r, nil, false
	}
	h.requests.Add(1)
	h.mu.Unlock()
	ctx, cancel := context.WithCancel(r.Context())
	original := r.Body
	ownerDone := make(chan struct{})
	stopOwner := context.AfterFunc(h.ctx, func() { defer close(ownerDone); cancel() })
	interrupted := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
		if original != nil {
			_ = original.Close()
		}
	})
	return r.WithContext(ctx), func() {
		if !stopOwner() {
			<-ownerDone
		}
		if !stopBody() {
			<-interrupted
		}
		cancel()
		h.requests.Done()
	}, true
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func response(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		status = 500
		raw = []byte(`{"code":"internal","message":"internal: response serialization failed"}`)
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
	response(w, r, status, p)
}
func forbidden(detail string) error { return core.Error{Kind: core.Forbidden, Detail: detail} }
func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	if request.Method == "HEAD" {
		w = headWriter{w}
	}
	b, ok := match(request)
	if !ok {
		http.NotFound(w, request)
		return
	}
	telemetryrequest.SelectedRoute(request, b.pattern)
	if !h.AllowsMethod(request) {
		var methods []string
		for _, candidate := range bindings {
			if candidate.pattern == b.pattern {
				methods = append(methods, candidate.method)
				if candidate.method == "GET" {
					methods = append(methods, "HEAD")
				}
			}
		}
		allow := strings.Join(methods, ",")
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	r, done, ok := h.begin(w, request)
	if !ok {
		return
	}
	defer done()
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if a.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return
	}
	human := caller.IsHuman(a)
	if !human && b.kind == "mint" {
		problem(w, r, forbidden("an agent session's credential cannot reveal or mint credentials — a person signed in to Otto must do this"))
		return
	}
	if !human && (b.kind == "all" || b.kind == "email-set" || b.kind == "email-verify") {
		problem(w, r, forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"))
		return
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if e = h.o.Guard(r, a, b.pattern); e != nil {
		problem(w, r, e)
		return
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(detail))
		return
	}
	decision, known := RoutePolicy(r.Method, b.pattern)
	if !known {
		problem(w, r, forbidden("route not permitted"))
		return
	}
	if !decision.Exempt {
		if e = access.NewGrantsRepo(h.o.Service.o.Store).CheckGlobal(r.Context(), a.EffectiveUser, decision.Feature, decision.Capability, "requires "+string(decision.Feature)+":"+decision.Capability.String()); e != nil {
			problem(w, r, e)
			return
		}
	}

	if !utf8.ValidString(b.id) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+b.param+"`")
		return
	}
	s := h.o.Service
	switch b.kind {
	case "email-get":
		value, e := s.GetEmailSender(r.Context(), a.EffectiveUser)
		if e != nil {
			problem(w, r, e)
			return
		}
		response(w, r, 200, value)
	case "email-set":
		fields, ok := httpjson.Decode(w, r, setEmailSenderSchema)
		if !ok {
			return
		}
		req := SetEmailSenderRequest{GmailAddress: *httpjson.StringField(fields, "gmail_address"), AppPassword: *httpjson.StringField(fields, "app_password")}
		value, e := s.SetEmailSender(r.Context(), a.EffectiveUser, req)
		if e != nil {
			problem(w, r, e)
			return
		}
		response(w, r, 200, value)
	case "email-verify":
		value, e := s.VerifyEmailSender(r.Context(), a.EffectiveUser)
		if e != nil {
			problem(w, r, e)
			return
		}
		response(w, r, 200, value)
	case "mint":
		fields, ok := httpjson.Decode(w, r, createShareSchema)
		if !ok {
			return
		}
		var req CreateShareRequest
		req.Role = *httpjson.StringField(fields, "role")
		req.Label = httpjson.StringField(fields, "label")
		req.RecipientEmail = httpjson.StringField(fields, "recipient_email")
		for key, target := range map[string]**int64{"ttl_secs": &req.TTLSeconds, "duration_secs": &req.DurationSeconds} {
			if raw, ok := fields[key]; ok {
				_ = json.Unmarshal(raw, target)
			}
		}
		value, e := s.Mint(r.Context(), a, b.id, r.Host, req)
		if e != nil {
			problem(w, r, e)
			return
		}
		response(w, r, 200, value)
	case "session":
		value, e := s.ListSession(r.Context(), a.EffectiveUser, b.id)
		if e != nil {
			problem(w, r, e)
			return
		}
		response(w, r, 200, struct {
			Shares []auth.ShareInfo `json:"shares"`
		}{value})
	case "mine":
		value, e := s.ListMine(r.Context(), a.EffectiveUser)
		if e != nil {
			problem(w, r, e)
			return
		}
		response(w, r, 200, value)
	case "revoke":
		if e = s.Revoke(r.Context(), a.EffectiveUser, b.id); e != nil {
			problem(w, r, e)
			return
		}
		w.WriteHeader(204)
	case "all":
		if e = s.RevokeAll(r.Context(), a.EffectiveUser); e != nil {
			problem(w, r, e)
			return
		}
		w.WriteHeader(204)
	case "posture":
		if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
			problem(w, r, auth.RootRefusal(r.Context()))
			return
		}
		value, e := SecurityPosture(r.Context(), s.o.Store, s.o.Transport, s.o.BaseURL)
		if e != nil {
			problem(w, r, e)
			return
		}
		response(w, r, 200, value)
	case "audit":
		q, ok := auditQuery(w, r)
		if !ok {
			return
		}
		if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
			problem(w, r, auth.RootRefusal(r.Context()))
			return
		}
		repo := audit.New(s.o.Store)
		entries, e := repo.List(r.Context(), q)
		if e != nil {
			problem(w, r, e)
			return
		}
		total, e := repo.Count(r.Context(), q)
		if e != nil {
			problem(w, r, e)
			return
		}
		response(w, r, 200, struct {
			Entries []audit.AuditEntry `json:"entries"`
			Total   int64              `json:"total"`
		}{entries, total})
	}
}
