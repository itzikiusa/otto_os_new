package findingagents

import (
	"errors"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

type HTTPOptions struct {
	Service *Service
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type Handler struct{ o HTTPOptions }

func NewHTTP(o HTTPOptions) (*Handler, error) {
	if o.Service == nil || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("finding agent HTTP requires actual service, authentication and source guard")
	}
	return &Handler{o}, nil
}
func Match(path string) (pattern, rawID string, action Action, ok bool) {
	parts := strings.Split(path, "/")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "api" || parts[2] != "v1" || parts[3] != "findings" || parts[4] == "" {
		return
	}
	switch parts[5] {
	case "fix":
		action = Fix
	case "verify":
		action = Verify
	case "regression-test":
		action = RegressionTest
	default:
		return
	}
	return "/api/v1/findings/{id}/" + parts[5], parts[4], action, true
}
func Handles(path string) bool { _, _, _, ok := Match(path); return ok }
func writeHTTP(w http.ResponseWriter, r *http.Request, status int, value any) {
	b, e := orderedjson.Marshal(value)
	if e != nil {
		status = 500
		_, p := core.AsProblem(e)
		b, _ = orderedjson.Marshal(p)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
func httpProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	writeHTTP(w, r, status, p)
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	pattern, id, action, found := Match(r.URL.EscapedPath())
	if !found {
		w.WriteHeader(404)
		return
	}
	telemetryrequest.SelectedRoute(r, pattern)
	ctx, release, e := h.o.Service.Admit(r.Context())
	if e != nil {
		_, problem := core.AsProblem(e)
		writeHTTP(w, r, http.StatusServiceUnavailable, problem)
		return
	}
	defer release()
	r = r.WithContext(ctx)
	a, e := h.o.Resolve(r)
	if e != nil {
		httpProblem(w, r, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		httpProblem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.o.Guard(r, a, pattern); e != nil {
		httpProblem(w, r, e)
		return
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	id, e = url.PathUnescape(id)
	if e != nil || !utf8.ValidString(id) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
		return
	}
	result, e := h.o.Service.Action(r.Context(), a.EffectiveUser, id, action)
	if e != nil {
		httpProblem(w, r, e)
		return
	}
	writeHTTP(w, r, 200, result)
}
