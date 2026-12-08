// Package activityhttp exposes source activity endpoints over the actual
// session manager's shared activity repository. This phase implements summary.
package activityhttp

import (
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/activitymodel"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

const SummaryPattern = "/api/v1/workspaces/{wid}/activity/summary"

type Options struct {
	Store   *state.Store
	Manager *sessionmanager.Manager
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type Handler struct {
	o     Options
	roles *access.RoleChecker
}

func NewSummary(o Options) (*Handler, error) {
	if o.Store == nil || o.Manager == nil || o.Resolve == nil || o.Guard == nil || !o.Manager.ActivityRepository().UsesStore(o.Store) {
		return nil, errors.New("activity summary requires actual manager activity, same state, authentication and host guard")
	}
	return &Handler{o, access.NewRoleChecker(o.Store)}, nil
}
func summaryWorkspace(path string) (string, bool) {
	p := strings.Split(path, "/")
	if len(p) != 7 || p[1] != "api" || p[2] != "v1" || p[3] != "workspaces" || p[4] == "" || p[5] != "activity" || p[6] != "summary" {
		return "", false
	}
	return p[4], true
}
func HandlesSummary(path string) bool { _, ok := summaryWorkspace(path); return ok }
func activityWrite(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		http.Error(w, "serialize activity response", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func activityProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	activityWrite(w, r, status, p)
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, ok := summaryWorkspace(r.URL.EscapedPath())
	if !ok {
		w.WriteHeader(404)
		return
	}
	telemetryrequest.SelectedRoute(r, SummaryPattern)
	actor, e := h.o.Resolve(r)
	if e != nil {
		activityProblem(w, r, e)
		return
	}
	if actor.EffectiveUser.ID == "" {
		activityProblem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.o.Guard(r, actor, SummaryPattern); e != nil {
		activityProblem(w, r, e)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(405)
		return
	}
	wid, e := url.PathUnescape(raw)
	if e != nil || !utf8.ValidString(wid) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `wid`")
		return
	}
	user := actor.EffectiveUser
	if e = h.roles.Check(r.Context(), user, wid, auth.Viewer); e != nil {
		activityProblem(w, r, e)
		return
	}
	repo := h.o.Manager.ActivityRepository()
	var rows []activitymodel.SessionActivitySummary
	if user.IsRoot || h.roles.Check(r.Context(), user, wid, auth.Admin) == nil {
		rows, e = repo.WorkspaceSummary(r.Context(), wid)
	} else {
		rows, e = repo.WorkspaceSummaryForUser(r.Context(), wid, user.ID)
	}
	if e != nil {
		activityProblem(w, r, e)
		return
	}
	activityWrite(w, r, 200, rows)
}
