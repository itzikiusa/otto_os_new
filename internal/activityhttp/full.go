package activityhttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/activityruntime"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/telemetryrequest"
)

const ClaudeIngestPath = "/api/v1/ingest/claude"
const CodexIngestPath = "/api/v1/ingest/codex"

type FullOptions struct {
	Options
	Service *activityruntime.Service
}
type FullHandler struct {
	summary *Handler
	session *SessionHandler
	service *activityruntime.Service
}

func NewFull(o FullOptions) (*FullHandler, error) {
	if o.Service == nil || !o.Service.UsesStore(o.Store) || !o.Service.UsesManager(o.Manager) {
		return nil, errors.New("activity full routes require same actual service/state/manager")
	}
	summary, e := NewSummary(o.Options)
	if e != nil {
		return nil, e
	}
	session, e := NewSessionRoutes(o.Options)
	if e != nil {
		return nil, e
	}
	session.full = o.Service
	return &FullHandler{summary, session, o.Service}, nil
}
func Handles(path string) bool {
	return HandlesSummary(path) || HandlesSessionRoutes(path) || path == ClaudeIngestPath || path == CodexIngestPath
}
func (h *FullHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	if path == ClaudeIngestPath || path == CodexIngestPath {
		// Both alternatives are fixed registered ingestion paths.
		telemetryrequest.SelectedRoute(r, path)
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(405)
			return
		}
		raw, ok := httpjson.DecodeField(w, r, httpjson.Field{Kind: httpjson.Value})
		if !ok {
			return
		}
		value, e := orderedjson.Decode(raw)
		if e != nil {
			httpjson.Text(w, 400, e.Error())
			return
		}
		// Public source routes use only the manager's token, never user bearer auth.
		sid, ok := ingestHeader(r, "X-Otto-Session")
		if ok {
			token, _ := ingestHeader(r, "X-Otto-Token")
			if path == ClaudeIngestPath {
				h.service.IngestClaude(r.Context(), sid, token, value)
			} else {
				h.service.IngestCodex(r.Context(), sid, token, value)
			}
		}
		w.WriteHeader(204)
		return
	}
	if HandlesSummary(path) {
		h.summary.ServeHTTP(w, r)
		return
	}
	h.session.ServeHTTP(w, r)
}
func ingestHeader(r *http.Request, name string) (string, bool) {
	values, ok := r.Header[http.CanonicalHeaderKey(name)]
	if !ok || len(values) == 0 {
		return "", false
	}
	v := values[0]
	for _, c := range []byte(v) {
		if c != 9 && (c < 32 || c > 126) {
			return "", false
		}
	}
	return v, true
}
func taskInputSchema() httpjson.Schema {
	return httpjson.Schema{Name: "TaskInput", Fields: []httpjson.Field{{Name: "ext_id", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "title", Kind: httpjson.String, Required: true}, {Name: "status", Kind: httpjson.String, Required: true}}}
}
func putTasksSchema() httpjson.Schema {
	s := taskInputSchema()
	return httpjson.Schema{Name: "PutTasksReq", Fields: []httpjson.Field{{Name: "tasks", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &s}}}}
}
func decodeTaskRows(raw json.RawMessage) ([]activityrepo.NewTask, error) {
	var rows []json.RawMessage
	if e := json.Unmarshal(raw, &rows); e != nil {
		return nil, e
	}
	out := make([]activityrepo.NewTask, 0, len(rows))
	for _, row := range rows {
		fields, e := serdejson.Parse(row, taskInputSchema())
		if e != nil {
			return nil, e
		}
		status := activitymodel.TaskStatusPending
		if p := httpjson.StringField(fields, "status"); p != nil {
			if v, ok := activitymodel.ParseTaskStatus(*p); ok {
				status = v
			}
		}
		out = append(out, activityrepo.NewTask{ExtID: httpjson.StringField(fields, "ext_id"), Title: *httpjson.StringField(fields, "title"), Status: status})
	}
	return out, nil
}
