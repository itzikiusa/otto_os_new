package automation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"otto/internal/auth"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/fsidentity"
	"otto/internal/httpjson"
	"otto/internal/workspaces"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type ScheduledHTTPOptions struct {
	Service          *ScheduledService
	Resolve          func(*http.Request) (auth.Context, error)
	Policy           ScheduledHTTPPolicy
	CadencePreviewer CadencePreviewFunc
}
type scheduledHTTP struct{ o ScheduledHTTPOptions }

func NewScheduledHTTP(o ScheduledHTTPOptions) (http.Handler, error) {
	if o.Service == nil || o.Service.ctx == nil || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("scheduled HTTP requires actual service, authentication and workspace/feature policy")
	}
	v := reflect.ValueOf(o.Policy)
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return nil, errors.New("scheduled HTTP requires nonnil policy")
	}
	return &scheduledHTTP{o}, nil
}

type scheduledRoute struct{ kind, pattern, allow, ws, id string }

func matchScheduledRoute(path string) scheduledRoute {
	p := strings.Split(path, "/")
	if len(p) < 5 || p[0] != "" || p[1] != "api" || p[2] != "v1" {
		return scheduledRoute{}
	}
	for _, s := range p[3:] {
		if s == "" {
			return scheduledRoute{}
		}
	}
	if len(p) == 6 && p[3] == "workspaces" && p[5] == "scheduled-tasks" {
		return scheduledRoute{"collection", "/api/v1/workspaces/{id}/scheduled-tasks", "GET,HEAD,POST", p[4], ""}
	}
	if p[3] != "scheduled-tasks" {
		return scheduledRoute{}
	}
	if len(p) == 5 {
		switch p[4] {
		case "presets":
			return scheduledRoute{"presets", "/api/v1/scheduled-tasks/presets", "GET,HEAD", "", ""}
		case "preview":
			return scheduledRoute{"preview", "/api/v1/scheduled-tasks/preview", "POST", "", ""}
		}
		return scheduledRoute{"task", "/api/v1/scheduled-tasks/{id}", "GET,HEAD,PATCH,DELETE", "", p[4]}
	}
	if len(p) == 6 {
		r := scheduledRoute{pattern: "/api/v1/scheduled-tasks/{id}/" + p[5], id: p[4]}
		switch p[5] {
		case "run":
			r.kind = "run"
			r.allow = "POST"
		case "runs":
			r.kind = "runs"
			r.allow = "GET,HEAD"
		case "convert-to-workflow":
			r.kind = "convert"
			r.allow = "POST"
		default:
			return scheduledRoute{}
		}
		return r
	}
	if len(p) == 7 && p[4] == "runs" {
		if p[6] == "report" {
			return scheduledRoute{"report", "/api/v1/scheduled-tasks/runs/{run_id}/report", "GET,HEAD", "", p[5]}
		}
		if p[6] == "cancel" {
			return scheduledRoute{"cancel", "/api/v1/scheduled-tasks/runs/{run_id}/cancel", "POST", "", p[5]}
		}
	}
	return scheduledRoute{}
}

type scheduledHeadWriter struct{ http.ResponseWriter }

func (w scheduledHeadWriter) Write(b []byte) (int, error) { return len(b), nil }
func scheduledJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	b, e := sourceJSON(v)
	if e != nil {
		http.Error(w, "internal: response serialization failed", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
func scheduledProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	scheduledJSON(w, r, status, p)
}
func (h *scheduledHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = scheduledHeadWriter{w}
	}
	rt := matchScheduledRoute(r.URL.EscapedPath())
	if rt.kind == "" {
		w.WriteHeader(404)
		return
	}
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		allowed = allowed || m == r.Method
	}
	if !allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	a, e := h.o.Resolve(r)
	if e == nil && a.EffectiveUser.ID == "" {
		e = core.Error{Kind: core.Unauthorized}
	}
	if e == nil && a.MCPOnly {
		e = core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
	}
	if e == nil {
		e = h.o.Policy.Authorize(r, a, rt.pattern)
	}
	if e == nil {
		e = scheduledScopeError(a)
	}
	if e != nil {
		scheduledProblem(w, r, e)
		return
	}
	for _, field := range []struct {
		name  string
		value *string
	}{{"id", &rt.ws}, {"id", &rt.id}} {
		if *field.value == "" {
			continue
		}
		value, err := url.PathUnescape(*field.value)
		if err != nil || !utf8.ValidString(value) {
			name := field.name
			if rt.kind == "report" || rt.kind == "cancel" {
				name = "run_id"
			}
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+name+"`")
			return
		}
		*field.value = value
	}
	var body map[string]json.RawMessage
	var ok bool
	if rt.kind == "collection" && r.Method == "POST" {
		body, ok = httpjson.Decode(w, r, scheduledCreateSchema())
		if !ok {
			return
		}
	}
	if rt.kind == "task" && r.Method == "PATCH" {
		body, ok = httpjson.Decode(w, r, scheduledUpdateSchema())
		if !ok {
			return
		}
	}
	if rt.kind == "preview" {
		body, ok = httpjson.Decode(w, r, httpjson.Schema{Name: "PreviewReq", Fields: []httpjson.Field{{Name: "schedule", Kind: httpjson.Value, Nullable: true, Default: true}, {Name: "timezone", Kind: httpjson.String, Nullable: true, Default: true}}})
		if !ok {
			return
		}
	}
	if rt.kind == "convert" {
		body, ok = httpjson.OptionalDecode(w, r, httpjson.Schema{Name: "ConvertTaskReq", Fields: []httpjson.Field{{Name: "disable_task", Kind: httpjson.Bool, Default: true}}})
		if !ok {
			return
		}
	}
	if e = h.handle(w, r, a, rt, body); e != nil {
		scheduledProblem(w, r, e)
	}
}
func (h *scheduledHTTP) role(ctx context.Context, a auth.Context, ws string, role auth.Role) error {
	return h.o.Policy.Workspace(ctx, a, ws, role)
}
func (h *scheduledHTTP) resolveProvider(ctx context.Context, ws, explicit string) string {
	var w *workspaces.Workspace
	if row, e := h.o.Service.o.Workspaces.Get(ctx, ws); e == nil {
		w = &row
	}
	return h.o.Service.o.Providers.ResolveOrFallback(ctx, w, &explicit, "scheduled_tasks")
}
func (h *scheduledHTTP) handle(w http.ResponseWriter, r *http.Request, a auth.Context, rt scheduledRoute, m map[string]json.RawMessage) error {
	ctx := r.Context()
	repo := h.o.Service.o.Tasks
	write := func(v any) { scheduledJSON(w, r, 200, v) }
	switch rt.kind {
	case "presets":
		write(BuiltinScheduledPresets())
		return nil
	case "preview":
		tz := scheduledString(m, "timezone", "")
		if e := checkTaskTimezone(tz); e != nil {
			return e
		}
		raw := json.RawMessage("null")
		if v := scheduledValue(m, "schedule"); v != nil {
			raw = *v
		}
		if e := cadence.Validate(raw); e != nil {
			return e
		}
		now := chronotime.Now()
		var next []string
		if h.o.CadencePreviewer != nil {
			if fires, err := h.o.CadencePreviewer(ctx, raw, tz, now, 5); err == nil && fires != nil {
				next = fires
			}
		}
		if next == nil {
			next = PreviewTaskFireTimes(raw, cadence.TaskTZ(tz), now, 5)
		}
		write(struct {
			Next []string `json:"next_fire_times"`
		}{next})
		return nil
	case "collection":
		if r.Method != "POST" {
			if e := h.role(ctx, a, rt.ws, auth.Viewer); e != nil {
				return e
			}
			if ws, e := h.o.Service.o.Workspaces.Get(ctx, rt.ws); e == nil && ws.Archived {
				write([]ScheduledTask{})
				return nil
			}
			v, e := repo.ListByWorkspace(ctx, rt.ws)
			if e == nil {
				write(v)
			}
			return e
		}
		return h.create(w, r, a, rt.ws, m)
	case "report", "cancel":
		run, e := repo.GetRun(ctx, rt.id)
		if e != nil {
			return e
		}
		role := auth.Viewer
		if rt.kind == "cancel" {
			role = auth.Editor
		}
		if e = h.role(ctx, a, run.WorkspaceID, role); e != nil {
			return e
		}
		if rt.kind == "report" {
			return h.report(w, r, run)
		}
		if run.Status != "running" {
			return core.Error{Kind: core.Conflict, Detail: "the run is not running"}
		}
		if !h.o.Service.CancelRun(rt.id) {
			return core.Error{Kind: core.Conflict, Detail: "the run is finishing (saving and delivering its report) and can no longer be stopped"}
		}
		write(struct {
			OK bool `json:"ok"`
		}{true})
		return nil
	}
	task, e := repo.Get(ctx, rt.id)
	if e != nil {
		return e
	}
	role := auth.Viewer
	if r.Method != "GET" && r.Method != "HEAD" {
		role = auth.Editor
	}
	if e = h.role(ctx, a, task.WorkspaceID, role); e != nil {
		return e
	}
	switch rt.kind {
	case "task":
		switch r.Method {
		case "GET", "HEAD":
			write(task)
		case "PATCH":
			patch := scheduledPatch(m)
			if patch.Enabled != nil && *patch.Enabled {
				if ws, e := h.o.Service.o.Workspaces.Get(ctx, task.WorkspaceID); e == nil && ws.Archived {
					return core.Error{Kind: core.Conflict, Detail: "workspace is archived"}
				}
			}
			return h.update(w, r, a, task, patch)
		case "DELETE":
			runs, e := repo.ListRuns(ctx, task.ID, 1)
			if e != nil {
				return e
			}
			if len(runs) > 0 && runs[0].Status == "running" {
				run := runs[0]
				if !h.o.Service.CancelRun(run.ID) {
					return core.Error{Kind: core.Conflict, Detail: "a run of this task is finishing (saving and delivering its report) — delete the task once it has finished"}
				}
				for i := 0; i <= 150; i++ {
					row, e := repo.GetRun(ctx, run.ID)
					if e != nil || row.Status != "running" {
						break
					}
					if i == 150 {
						break
					}
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(100 * time.Millisecond):
					}
				}
			}
			if e := repo.Delete(ctx, task.ID); e != nil {
				return e
			}
			write(struct {
				OK bool `json:"ok"`
			}{true})
		}
	case "run":
		if ws, e := h.o.Service.o.Workspaces.Get(ctx, task.WorkspaceID); e == nil && ws.Archived {
			return core.Error{Kind: core.Conflict, Detail: "workspace is archived"}
		}
		v, e := h.o.Service.SpawnRun(ctx, task, "manual")
		if e != nil {
			return e
		}
		write(v)
	case "runs":
		v, e := repo.ListRuns(ctx, task.ID, 100)
		if e != nil {
			return e
		}
		write(v)
	case "convert":
		return h.convert(w, r, a, task, scheduledBool(m, "disable_task", false))
	}
	return nil
}
func (h *scheduledHTTP) create(w http.ResponseWriter, r *http.Request, a auth.Context, ws string, m map[string]json.RawMessage) error {
	ctx := r.Context()
	if e := h.role(ctx, a, ws, auth.Editor); e != nil {
		return e
	}
	if space, e := h.o.Service.o.Workspaces.Get(ctx, ws); e == nil && space.Archived {
		return core.Error{Kind: core.Conflict, Detail: "workspace is archived"}
	}
	name := strings.TrimSpace(scheduledString(m, "name", ""))
	if name == "" {
		return invalidTask("name is required")
	}
	provider := h.resolveProvider(ctx, ws, scheduledString(m, "provider", ""))
	if e := checkTaskProvider(provider); e != nil {
		return e
	}
	kind := scheduledString(m, "kind", "agent_prompt")
	if e := checkTaskKind(kind); e != nil {
		return e
	}
	sandbox := scheduledString(m, "sandbox", "none")
	if e := checkTaskSandbox(sandbox); e != nil {
		return e
	}
	retries := int64(0)
	if v := scheduledInt(m, "max_retries"); v != nil {
		retries = *v
	}
	if e := checkTaskRetries(retries); e != nil {
		return e
	}
	tz := scheduledString(m, "timezone", "UTC")
	if e := checkTaskTimezone(tz); e != nil {
		return e
	}
	schedule := json.RawMessage(`{"cadence":"interval","every_min":60}`)
	if v := scheduledValue(m, "schedule"); v != nil {
		schedule = *v
	}
	if e := cadence.Validate(schedule); e != nil {
		return e
	}
	wf := httpjson.StringField(m, "workflow_id")
	if wf != nil && *wf == "" {
		wf = nil
	}
	if kind == "workflow" {
		if e := h.validateWorkflow(ctx, ws, wf); e != nil {
			return e
		}
	}
	destination := json.RawMessage(`{"type":"none"}`)
	if v := scheduledValue(m, "destination"); v != nil {
		destination = *v
	}
	next := taskNext(schedule, tz)
	input := DefaultScheduledTask(ws, name)
	input.Kind = kind
	input.Prompt = scheduledString(m, "prompt", "")
	input.Skill = httpjson.StringField(m, "skill")
	if input.Skill != nil && *input.Skill == "" {
		input.Skill = nil
	}
	input.Provider = provider
	input.Model = scheduledString(m, "model", "")
	input.CWD = scheduledString(m, "cwd", "")
	input.Schedule = schedule
	input.Destination = destination
	input.Enabled = scheduledBool(m, "enabled", true)
	input.CreatedBy = &a.EffectiveUser.ID
	input.Timezone = tz
	input.WorkflowID = wf
	input.Sandbox = sandbox
	input.MaxRetries = retries
	input.NotifyOnChange = scheduledBool(m, "notify_on_change", false)
	input.AttachProof = scheduledBool(m, "attach_proof", false)
	task, e := h.o.Service.o.Tasks.Create(ctx, input)
	if e != nil {
		return e
	}
	_, _ = h.o.Service.o.Tasks.SettleGeneration(ctx, task.ID, task.ScheduleGeneration, nil, "", next)
	task, e = h.o.Service.o.Tasks.Get(ctx, task.ID)
	if e == nil {
		scheduledJSON(w, r, 200, task)
	}
	return e
}
func taskNext(spec json.RawMessage, tz string) *string {
	next := cadence.NextRun(spec, chronotime.Now(), cadence.TaskTZ(tz))
	if next == nil {
		return nil
	}
	s := next.RFC3339()
	return &s
}
func (h *scheduledHTTP) update(w http.ResponseWriter, r *http.Request, a auth.Context, task ScheduledTask, p ScheduledTaskPatch) error {
	ctx := r.Context()
	changes := scheduledOwnerChanges(task, p)
	if len(changes) > 0 && (task.CreatedBy == nil || *task.CreatedBy != a.EffectiveUser.ID) && h.role(ctx, a, task.WorkspaceID, auth.Admin) != nil {
		return core.Error{Kind: core.Forbidden, Detail: "only the task's owner or a workspace admin can change its " + strings.Join(changes, ", ") + " — it runs as its owner"}
	}
	if p.Provider != nil {
		if e := checkTaskProvider(*p.Provider); e != nil {
			return e
		}
	}
	if p.Schedule != nil {
		if e := cadence.Validate(*p.Schedule); e != nil {
			return e
		}
	}
	if p.Sandbox != nil {
		if e := checkTaskSandbox(*p.Sandbox); e != nil {
			return e
		}
	}
	if p.MaxRetries != nil {
		if e := checkTaskRetries(*p.MaxRetries); e != nil {
			return e
		}
	}
	if p.Timezone != nil {
		if e := checkTaskTimezone(*p.Timezone); e != nil {
			return e
		}
	}
	if task.Kind == "workflow" {
		wf := task.WorkflowID
		if p.WorkflowID != nil {
			if *p.WorkflowID == nil {
				return invalidTask("a workflow task needs a workflow_id; delete the task instead")
			}
			wf = *p.WorkflowID
		}
		if e := h.validateWorkflow(ctx, task.WorkspaceID, wf); e != nil {
			return e
		}
	}
	v, e := h.o.Service.o.Tasks.UpdateWithNextRun(ctx, task.ID, p, func(v ScheduledTask) *string { return taskNext(v.Schedule, v.Timezone) })
	if e == nil {
		scheduledJSON(w, r, 200, v)
	}
	return e
}
func (h *scheduledHTTP) report(w http.ResponseWriter, r *http.Request, run ScheduledTaskRun) error {
	if run.ReportRel == nil {
		return core.Error{Kind: core.NotFound, Detail: "no report for this run"}
	}
	root := filepath.Join(h.o.Service.o.DataDir, "scheduled")
	canonicalRoot, e := fsidentity.Canonical(root)
	if e != nil {
		return internal("reports root: " + e.Error())
	}
	candidate := *run.ReportRel
	if !filepath.IsAbs(candidate) {
		candidate = root + string(os.PathSeparator) + candidate
	}
	canonical, e := fsidentity.Canonical(candidate)
	if e != nil {
		return core.Error{Kind: core.NotFound, Detail: "report file missing"}
	}
	rel, e := filepath.Rel(canonicalRoot, canonical)
	if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return core.Error{Kind: core.Forbidden, Detail: "report path escapes the reports root"}
	}
	b, e := os.ReadFile(canonical)
	if e != nil {
		return internal("read report: " + e.Error())
	}
	if !utf8.Valid(b) {
		return internal("read report: stream did not contain valid UTF-8")
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
	return nil
}
