package skillshttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/orderedjson"
	"otto/internal/skilleval"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/skillreview"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
)

// Options borrows actual same-store services. Resolve and Guard are the host's
// authentication and managed-credential policy, never effect callbacks.
type Options struct {
	Store    *state.Store
	Roles    *access.RoleChecker
	Grants   *access.GrantsRepo
	Golden   *skillrepo.GoldenTasksRepo
	Matrices *skillrepo.MatricesRepo
	Evals    *skillrepo.EvalsRepo
	Review   *skillreview.Runtime
	Eval     *skilleval.Runtime
	Events   *events.Bus
	Resolve  func(*http.Request) (auth.Context, error)
	Guard    func(*http.Request, auth.Context, string) error
}
type Handler struct{ o Options }

func New(o Options) (*Handler, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || !o.Roles.UsesStore(o.Store) || !o.Grants.UsesStore(o.Store) || !o.Golden.UsesStore(o.Store) || !o.Matrices.UsesStore(o.Store) || !o.Evals.UsesStore(o.Store) || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("Skills HTTP requires actual same-store roles, grants, golden, matrix and eval repositories plus host authentication/credential guard")
	}
	if o.Review != nil && !o.Review.UsesStore(o.Store) {
		return nil, errors.New("Skills HTTP review runtime belongs to another store")
	}
	if o.Eval != nil && (!o.Eval.UsesStore(o.Store) || o.Events == nil || !o.Eval.UsesEvents(o.Events)) {
		return nil, errors.New("Skills HTTP eval runtime must share actual state and events")
	}
	if o.Review != nil && o.Events != nil && !o.Review.UsesEvents(o.Events) {
		return nil, errors.New("Skills HTTP review runtime belongs to another event bus")
	}
	return &Handler{o}, nil
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func send(w http.ResponseWriter, r *http.Request, status int, v any) {
	var b []byte
	var e error
	if value, ok := v.(*orderedjson.Object); ok {
		b, e = orderedjson.Marshal(value)
	} else {
		b, e = skillmodel.Marshal(v)
	}
	if e != nil {
		status = 500
		b = []byte(`{"code":"internal","message":"internal: JSON encoding failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	send(w, r, status, p)
}
func forbidden(detail string) error { return core.Error{Kind: core.Forbidden, Detail: detail} }
func (h *Handler) authorize(r *http.Request, b HTTPBinding) (auth.Context, error) {
	a, e := h.o.Resolve(r)
	if e != nil {
		return a, e
	}
	if a.EffectiveUser.ID == "" {
		return a, core.Error{Kind: core.Unauthorized}
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	human := caller.IsHuman(a)
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if a.MCPOnly {
		return a, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	if !human && !read && (b.Pattern == "/api/v1/skill-reviews/{id}/apply" || b.Pattern == "/api/v1/skill-evaluations/{id}/promote" || b.Pattern == "/api/v1/settings/skill-eval") {
		return a, forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
	}
	if e = h.o.Guard(r, a, b.Pattern); e != nil {
		return a, e
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		return a, forbidden(detail)
	}
	need := access.View
	if !read {
		need = access.Edit
	}
	if b.Pattern == "/api/v1/settings/skill-eval" {
		need = access.View
		if b.Method == "PUT" {
			need = access.Admin
		}
	}
	if b.Pattern == "/api/v1/skill-evaluations/{id}/promote" {
		need = access.Admin
	}
	return a, h.o.Grants.CheckGlobal(r.Context(), a.EffectiveUser, access.SkillEval, need, "requires skill_eval:"+need.String())
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	allow := []string{}
	matchedPattern := ""
	for _, b := range bindings {
		if !h.available(b) {
			continue
		}
		p, ok := match(b.Pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, b.Pattern)
		matchedPattern = b.Pattern
		allow = append(allow, b.Method)
		if b.Method == "GET" {
			allow = append(allow, "HEAD")
		}
		if b.Method != r.Method && !(b.Method == "GET" && r.Method == "HEAD") {
			continue
		}
		a, e := h.authorize(r, b)
		if e != nil {
			problem(w, r, e)
			return
		}
		if p["_error"] != "" {
			httpjson.Text(w, 400, p["_error"])
			return
		}
		if raw, ok := p["index"]; ok {
			n, e := strconv.ParseUint(strings.TrimPrefix(raw, "+"), 10, 64)
			if e != nil {
				position := 1
				if strings.Contains(b.Pattern, "/iterations/") {
					position = 2
				}
				httpjson.Text(w, 400, fmt.Sprintf("Invalid URL: Cannot parse value at index %d with value `%s` to a `usize`", position, raw))
				return
			}
			p["index"] = strconv.FormatUint(n, 10)
		}
		h.handle(w, r, a, b, p)
		return
	}
	if len(allow) > 0 {
		// Source protected route layers also wrap the method-router fallback.
		// Classify the ORIGINAL method; a neighboring GET must not turn an
		// unsupported PUT into a View operation before its eventual405.
		if _, e := h.authorize(r, HTTPBinding{Method: r.Method, Pattern: matchedPattern}); e != nil {
			problem(w, r, e)
			return
		}
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
	} else {
		w.WriteHeader(404)
	}
}
func decode[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var zero T
	fields, ok := httpjson.Decode(w, r, skillmodel.SchemaFor[T]())
	if !ok {
		return zero, false
	}
	raw, e := json.Marshal(fields)
	if e != nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: e.Error()})
		return zero, false
	}
	value, e := skillmodel.DecodeJSON[T](raw)
	if e != nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: "validated skill DTO: " + e.Error()})
		return zero, false
	}
	return value, true
}
func (h *Handler) handle(w http.ResponseWriter, r *http.Request, a auth.Context, b HTTPBinding, p map[string]string) {
	var value any
	var e error
	switch b.Pattern {
	case "/api/v1/workspaces/{id}/skill-reviews":
		if b.Method == "GET" {
			value, e = h.o.Review.List(r.Context(), a.EffectiveUser, p["id"])
		} else {
			q, ok := decode[skillmodel.StartSkillReviewReq](w, r)
			if !ok {
				return
			}
			value, e = h.o.Review.Start(r.Context(), a.EffectiveUser, p["id"], q)
		}
	case "/api/v1/skill-reviews/{id}":
		if b.Method == "GET" {
			value, e = h.o.Review.Get(r.Context(), a.EffectiveUser, p["id"])
		} else {
			e = h.o.Review.Delete(r.Context(), a.EffectiveUser, p["id"])
			if e == nil {
				w.WriteHeader(204)
				return
			}
		}
	case "/api/v1/skill-reviews/{id}/cancel":
		value, e = h.o.Review.Cancel(r.Context(), a.EffectiveUser, p["id"])
	case "/api/v1/skill-reviews/{id}/agents/{index}/retry":
		index, _ := strconv.ParseUint(p["index"], 10, 64)
		value, e = h.o.Review.Retry(r.Context(), a.EffectiveUser, p["id"], index)
	case "/api/v1/skill-reviews/{id}/apply":
		q, ok := decode[skillmodel.ApplySkillFixReq](w, r)
		if !ok {
			return
		}
		value, e = h.o.Review.Apply(r.Context(), a.EffectiveUser, p["id"], q)
	default:
		if strings.Contains(b.Pattern, "skill-evaluations") || strings.Contains(b.Pattern, "skill-sources") || b.Pattern == "/api/v1/settings/skill-eval" {
			h.handleEval(w, r, a, b, p)
			return
		}
		h.handleLab(w, r, a, b, p)
		return
	}
	if e != nil {
		problem(w, r, e)
	} else {
		send(w, r, 200, value)
	}
}
