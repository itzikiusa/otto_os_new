package activityhttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/activityruntime"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/resourceaccess"
	"otto/internal/telemetryrequest"
	"strings"
	"unicode/utf8"
)

const TrailPattern = "/api/v1/workspaces/{wid}/sessions/{sid}/trail"
const TasksPattern = "/api/v1/workspaces/{wid}/sessions/{sid}/tasks"

type SessionHandler struct {
	o         Options
	roles     *access.RoleChecker
	resources *resourceaccess.Checker
	full      *activityruntime.Service
}

// NewSessionRoutes implements GET trail/tasks and POST trail only. Task list
// replacement and provider ingest require the real completion-proof owner.
func NewSessionRoutes(o Options) (*SessionHandler, error) {
	if _, e := NewSummary(o); e != nil {
		return nil, e
	}
	if o.Manager == nil {
		return nil, errors.New("activity requires manager")
	}
	return &SessionHandler{o: o, roles: access.NewRoleChecker(o.Store), resources: resourceaccess.New(o.Store)}, nil
}
func sessionPath(path string) (wid, sid, kind string, ok bool) {
	p := strings.Split(path, "/")
	if len(p) != 8 || p[1] != "api" || p[2] != "v1" || p[3] != "workspaces" || p[4] == "" || p[5] != "sessions" || p[6] == "" || (p[7] != "trail" && p[7] != "tasks") {
		return
	}
	return p[4], p[6], p[7], true
}
func HandlesSessionRoutes(path string) bool { _, _, _, ok := sessionPath(path); return ok }
func appendSchema() httpjson.Schema {
	return httpjson.Schema{Name: "AppendTrailReq", Fields: []httpjson.Field{{Name: "source", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "kind", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "level", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "summary", Kind: httpjson.String, Required: true}, {Name: "detail", Kind: httpjson.Value, Nullable: true, Default: true}}}
}
func (h *SessionHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	wid, sid, kind, ok := sessionPath(r.URL.EscapedPath())
	if !ok {
		w.WriteHeader(404)
		return
	}
	pattern := TrailPattern
	if kind == "tasks" {
		pattern = TasksPattern
	}
	telemetryrequest.SelectedRoute(r, pattern)
	a, e := h.o.Resolve(r)
	if e != nil {
		activityProblem(w, r, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		activityProblem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.o.Guard(r, a, pattern); e != nil {
		activityProblem(w, r, e)
		return
	}
	allowed := r.Method == "GET" || r.Method == "HEAD" || kind == "trail" && r.Method == "POST" || kind == "tasks" && r.Method == "PUT" && h.full != nil
	if !allowed {
		allow := "GET,HEAD"
		if kind == "trail" {
			allow += ",POST"
		} else if h.full != nil {
			allow += ",PUT"
		}
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	for _, field := range []struct {
		name string
		dest *string
	}{{"wid", &wid}, {"sid", &sid}} {
		value, e := url.PathUnescape(*field.dest)
		if e != nil || !utf8.ValidString(value) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+field.name+"`")
			return
		}
		*field.dest = value
	}
	var body map[string]json.RawMessage
	if r.Method == "POST" || r.Method == "PUT" {
		var ok bool
		schema := appendSchema()
		if r.Method == "PUT" {
			schema = putTasksSchema()
		}
		body, ok = httpjson.Decode(w, r, schema)
		if !ok {
			return
		}
	}
	minimum := auth.Viewer
	if r.Method == "POST" || r.Method == "PUT" {
		minimum = auth.Editor
	}
	if e = h.roles.Check(r.Context(), a.EffectiveUser, wid, minimum); e != nil {
		activityProblem(w, r, e)
		return
	}
	session, e := h.o.Manager.Get(r.Context(), sid)
	if e != nil {
		activityProblem(w, r, e)
		return
	}
	if session.WorkspaceID != wid {
		activityProblem(w, r, core.Error{Kind: core.NotFound, Detail: "session is not in this workspace"})
		return
	}
	if e = h.resources.Check(r.Context(), a.EffectiveUser, session); e != nil {
		activityProblem(w, r, e)
		return
	}
	if !access.SessionOwnerOrAdmin(r.Context(), h.roles, a.EffectiveUser, wid, session.CreatedBy) {
		activityProblem(w, r, core.Error{Kind: core.Forbidden, Detail: "not the session owner or a workspace admin"})
		return
	}
	repo := h.o.Manager.ActivityRepository()
	var result any
	if r.Method == "POST" {
		source := activitymodel.TrailSourceUser
		if p := httpjson.StringField(body, "source"); p != nil {
			if v, ok := activitymodel.ParseTrailSource(*p); ok {
				source = v
			}
		}
		k := activitymodel.TrailKindNote
		if p := httpjson.StringField(body, "kind"); p != nil {
			if v, ok := activitymodel.ParseTrailKind(*p); ok {
				k = v
			}
		}
		level := activitymodel.TrailLevelInfo
		if p := httpjson.StringField(body, "level"); p != nil {
			if v, ok := activitymodel.ParseTrailLevel(*p); ok {
				level = v
			}
		}
		var detail *json.RawMessage
		if raw, ok := body["detail"]; ok && string(raw) != "null" {
			v, err := orderedjson.Decode(raw)
			if err != nil {
				activityProblem(w, r, core.Error{Kind: core.Internal, Detail: err.Error()})
				return
			}
			raw, err = orderedjson.Marshal(capTrailDetail(v))
			if err != nil {
				activityProblem(w, r, core.Error{Kind: core.Internal, Detail: err.Error()})
				return
			}
			d := json.RawMessage(raw)
			detail = &d
		}
		summary := httpjson.StringField(body, "summary")
		result, e = h.o.Manager.AppendActivityTrail(r.Context(), activityrepo.NewTrail{SessionID: sid, WorkspaceID: wid, Source: source, Kind: k, Level: level, Summary: *summary, Detail: detail})
	} else if r.Method == "PUT" {
		tasks, err := decodeTaskRows(body["tasks"])
		if err != nil {
			activityProblem(w, r, core.Error{Kind: core.Internal, Detail: err.Error()})
			return
		}
		result, e = h.full.ReplaceTasks(r.Context(), session, tasks)
	} else if kind == "trail" {
		result, e = repo.ListTrail(r.Context(), sid, 500)
	} else {
		result, e = repo.ListTasks(r.Context(), sid)
	}
	if e != nil {
		activityProblem(w, r, e)
		return
	}
	activityWrite(w, r, 200, result)
}
