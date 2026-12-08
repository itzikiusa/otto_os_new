package insights

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/insightsarchive"
	"otto/internal/insightsroute"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type HTTPOptions struct {
	Service           *Service
	Resolve           func(*http.Request) (auth.Context, error)
	Guard             func(*http.Request, auth.Context, string) error
	ReadSavedReport   SavedReportReader
	ReadLatestReports insightsarchive.LatestReportsReader
}
type httpHandler struct {
	*insightsroute.Handler
	o HTTPOptions
}

type HTTPBinding = insightsroute.HTTPBinding

func HTTPBindings() []HTTPBinding { return insightsroute.HTTPBindings() }

func NewHTTP(o HTTPOptions) (http.Handler, error) {
	if o.Service == nil || o.Service.ctx == nil || o.Resolve == nil || o.Guard == nil {
		return nil, fmt.Errorf("insights HTTP requires constructed service, actual authentication and host credential guard")
	}
	h := &httpHandler{o: o}
	admission, err := insightsroute.New(insightsroute.Options{Store: o.Service.o.Store, Resolve: o.Resolve, Guard: o.Guard, Serve: h.handle})
	if err != nil {
		return nil, err
	}
	h.Handler = admission
	return h, nil
}

func sendJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	insightsroute.SendJSON(w, r, status, value)
}
func problem(w http.ResponseWriter, r *http.Request, err error) { insightsroute.Problem(w, r, err) }

type RunReq struct {
	Period string `json:"period"`
	Offset int64  `json:"offset"`
}
type RunResp struct {
	Started        bool    `json:"started"`
	RunID          *string `json:"run_id,omitempty"`
	ReportKey      *string `json:"report_key,omitempty"`
	ReportRevision *string `json:"report_revision"`
	Reason         *string `json:"reason,omitempty"`
	Attached       bool    `json:"attached,omitempty"`
}

func (h *httpHandler) handle(w http.ResponseWriter, r *http.Request, a auth.Context, b HTTPBinding, p map[string]string) {
	s := h.o.Service
	ctx, done, e := s.admit(r.Context())
	if e != nil {
		problem(w, r, e)
		return
	}
	defer done()
	r = r.WithContext(ctx)
	switch b.Pattern {
	case "/api/v1/insights/config":
		if b.Method == "PUT" {
			fields, ok := httpjson.Decode(w, r, configSchema)
			if !ok {
				return
			}
			var cfg Config
			raw, _ := json.Marshal(fields)
			_ = json.Unmarshal(raw, &cfg)
			if e := insightsroute.RequireRoot(r, a); e != nil {
				problem(w, r, e)
				return
			}
			if e := WriteConfig(s.dir, cfg); e != nil {
				problem(w, r, core.Error{Kind: core.Internal, Detail: "write insights config: " + e.Error()})
				return
			}
			sendJSON(w, r, 200, cfg)
		} else {
			sendJSON(w, r, 200, ConfigView{Config: ReadConfig(s.dir), ScheduleStatus: ReadScheduleStatus(s.dir)})
		}
	case "/api/v1/insights/reports":
		values, ok := insightsroute.ReportListQuery(w, r)
		if !ok {
			return
		}
		q := ReportsQuery{}
		if v, ok := values["offset"]; ok {
			x := v.(uint64)
			q.Offset = &x
		}
		if v, ok := values["limit"]; ok {
			x := v.(uint64)
			q.Limit = &x
		}
		q.Summaries, _ = values["summaries"].(bool)
		q.Latest, _ = values["latest"].(bool)
		if h.o.ReadLatestReports != nil && insightsroute.LatestReportPreview(values) {
			if rows, ok := insightsarchive.ReadLatestReports(ctx, s.dir, h.o.ReadLatestReports); ok {
				sendJSON(w, r, 200, rows)
				return
			}
		}
		sendJSON(w, r, 200, reportPage(s.dir, q))
	case "/api/v1/insights/report-status":
		values, ok := query(w, r, map[string]string{"key": "required", "summary": "bool"})
		if !ok {
			return
		}
		summary, _ := values["summary"].(bool)
		key := values["key"].(string)
		if summary && h.o.ReadSavedReport != nil {
			if status, ok := readSavedReport(ctx, s.dir, key, h.o.ReadSavedReport); ok {
				sendJSON(w, r, 200, status)
				return
			}
		}
		status, e := ReportStatusAt(s.dir, key, summary)
		if e != nil {
			problem(w, r, e)
			return
		}
		sendJSON(w, r, 200, status)
	case "/api/v1/insights/report":
		values, ok := query(w, r, map[string]string{"path": "required"})
		if !ok {
			return
		}
		base, e := filepath.EvalSymlinks(s.dir)
		if e != nil {
			problem(w, r, core.Error{Kind: core.Internal, Detail: "insights dir: " + e.Error()})
			return
		}
		base, e = filepath.Abs(base)
		if e != nil {
			problem(w, r, core.Error{Kind: core.Internal, Detail: "insights dir: " + e.Error()})
			return
		}
		path := values["path"].(string)
		if path == "" {
			problem(w, r, core.Error{Kind: core.NotFound, Detail: "report"})
			return
		}
		path, e = filepath.EvalSymlinks(path)
		if e != nil {
			problem(w, r, core.Error{Kind: core.NotFound, Detail: "report"})
			return
		}
		path, e = filepath.Abs(path)
		if e != nil {
			problem(w, r, core.Error{Kind: core.NotFound, Detail: "report"})
			return
		}
		relative, e := filepath.Rel(base, path)
		if e != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			problem(w, r, core.Error{Kind: core.Forbidden, Detail: "path is outside the insights directory"})
			return
		}
		body, e := os.ReadFile(path)
		if e != nil || !utf8.Valid(body) {
			problem(w, r, core.Error{Kind: core.NotFound, Detail: "report"})
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(200)
		if r.Method != "HEAD" {
			_, _ = w.Write(body)
		}
	case "/api/v1/insights/runs/active":
		sendJSON(w, r, 200, s.active(ctx))
	case "/api/v1/insights/runs/{id}/cancel":
		if e := insightsroute.RequireRoot(r, a); e != nil {
			problem(w, r, e)
			return
		}
		if e := s.Cancel(ctx, p["id"]); e != nil {
			problem(w, r, e)
			return
		}
		w.WriteHeader(204)
	case "/api/v1/insights/run":
		fields, ok := httpjson.Decode(w, r, insightsroute.RunSchema)
		if !ok {
			return
		}
		req := RunReq{Offset: 1}
		raw, _ := json.Marshal(fields)
		_ = json.Unmarshal(raw, &req)
		if e := insightsroute.RequireRoot(r, a); e != nil {
			problem(w, r, e)
			return
		}
		kind, ok := FromPeriod(req.Period)
		if !ok {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("period must be day|week|month, got '%s'", req.Period)})
			return
		}
		offset := max(0, req.Offset)
		asOf := dayOf(time.Now())
		start, end, ok := RequestedPeriod(kind, offset, asOf)
		if !ok {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "report offset is out of range"})
			return
		}
		key := PeriodKey(kind, start, end)
		for _, run := range s.active(ctx) {
			if run.ReportKey == key {
				sendJSON(w, r, 200, RunResp{Started: true, RunID: strptr(run.RunID), ReportKey: strptr(run.ReportKey), ReportRevision: run.ReportRevision, Attached: true})
				return
			}
		}
		status, e := ReportStatusAt(s.dir, key, false)
		if e != nil {
			problem(w, r, e)
			return
		}
		started := chronotime.Now()
		id, e := s.run(ctx, kind, offset, asOf, Manual)
		if e != nil {
			problem(w, r, e)
			return
		}
		if id == nil {
			reason := "the 'insights' skill is not installed, or no workspace is available to host the run"
			sendJSON(w, r, 200, RunResp{Reason: &reason})
			return
		}
		attached := false
		revision := status.HTMLRevision
		globalActive.mu.Lock()
		if run := globalActive.runs.Live(s.dir, key, func(ActiveRun) bool { return true }); run != nil && run.RunID == *id && run.StartedAt.Before(started) {
			attached = true
			revision = run.ReportRevision
		}
		globalActive.mu.Unlock()
		sendJSON(w, r, 200, RunResp{Started: true, RunID: id, ReportKey: &key, ReportRevision: revision, Attached: attached})
	}
}
