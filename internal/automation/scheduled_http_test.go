package automation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/workflows"
	"path/filepath"
	"strings"
	"testing"
)

type scheduledHTTPFixture struct {
	s       *ScheduledService
	o       ScheduledOptions
	h       http.Handler
	options ScheduledHTTPOptions
	tokens  map[string]string
	users   map[string]identity.User
}

func scheduledHTTPSetup(t *testing.T) *scheduledHTTPFixture {
	t.Helper()
	s, o := scheduledServiceFixture(t)
	f := &scheduledHTTPFixture{s: s, o: o, tokens: map[string]string{}, users: map[string]identity.User{}}
	ctx := context.Background()
	repo := identity.New(o.Tasks.store)
	owner, e := repo.Get(ctx, "owner")
	must(t, e)
	f.users["owner"] = owner
	for _, name := range []string{"bob", "admin", "viewer", "outsider", "denied", "root"} {
		u, e := repo.Create(ctx, name, "fixture", name, name == "root")
		must(t, e)
		f.users[name] = u
	}
	for name, u := range f.users {
		if name != "denied" {
			must(t, access.NewGrantsRepo(o.Tasks.store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.Edit}}))
		}
		token, _, e := auth.New(o.Tasks.store).IssueAPIToken(ctx, u.ID, nil)
		must(t, e)
		f.tokens[name] = token
	}
	for name, role := range map[string]string{"owner": "editor", "bob": "editor", "admin": "admin", "viewer": "viewer", "denied": "editor"} {
		_, e := o.Tasks.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('ws',?,?)`, f.users[name].ID, role)
		must(t, e)
	}
	f.options = ScheduledHTTPOptions{Service: s, Resolve: func(r *http.Request) (auth.Context, error) {
		return auth.New(o.Tasks.store).Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Policy: NewScheduledHTTPPolicy(o.Tasks.store, func(*http.Request, auth.Context, string) error { return nil })}
	f.h, e = NewScheduledHTTP(f.options)
	must(t, e)
	return f
}
func (f *scheduledHTTPFixture) call(t *testing.T, who, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+f.tokens[who])
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func scheduledStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("got %d want %d: %s", w.Code, want, w.Body.String())
	}
}
func scheduledTaskHTTP(t *testing.T, w *httptest.ResponseRecorder) ScheduledTask {
	t.Helper()
	scheduledStatus(t, w, 200)
	var v ScheduledTask
	must(t, json.Unmarshal(w.Body.Bytes(), &v))
	return v
}
func TestScheduledHTTPSourceValidatorsPreviewAndPresets(t *testing.T) {
	for _, p := range []string{"claude", "codex", "agy", "shell", "", "my-custom-agent", " a_b-1 "} {
		must(t, checkTaskProvider(p))
	}
	if checkTaskProvider("bad provider!") == nil {
		t.Fatal("invalid provider")
	}
	for _, s := range []string{"none", "worktree"} {
		must(t, checkTaskSandbox(s))
	}
	if checkTaskSandbox("vm") == nil {
		t.Fatal("sandbox")
	}
	for _, s := range []string{"agent_prompt", "workflow"} {
		must(t, checkTaskKind(s))
	}
	if checkTaskKind("magic") == nil {
		t.Fatal("kind")
	}
	must(t, checkTaskRetries(0))
	must(t, checkTaskRetries(5))
	if checkTaskRetries(6) == nil || checkTaskRetries(-1) == nil {
		t.Fatal("retry")
	}
	for _, s := range []string{"UTC", "Europe/London", "", " Asia/Jerusalem "} {
		must(t, checkTaskTimezone(s))
	}
	for _, s := range []string{"Mars/Phobos", "Local", "/etc/localtime"} {
		if checkTaskTimezone(s) == nil {
			t.Fatal(s)
		}
	}
	from, e := chronotime.ParseRFC3339("2026-10-05T12:00:00Z")
	must(t, e)
	fires := PreviewTaskFireTimes(json.RawMessage(`{"cadence":"cron","expr":"0 9 * * 0"}`), cadence.TaskTZ("UTC"), from, 5)
	if len(fires) != 5 || fires[0] != "2026-10-11T09:00:00+00:00" || fires[1] != "2026-10-18T09:00:00+00:00" {
		t.Fatal(fires)
	}
	daily := PreviewTaskFireTimes(json.RawMessage(`{"cadence":"daily","at":"09:00"}`), cadence.TaskTZ("Asia/Jerusalem"), from, 2)
	if len(daily) != 2 || daily[0] != "2026-10-06T06:00:00+00:00" {
		t.Fatal(daily)
	}
	if len(PreviewTaskFireTimes(json.RawMessage(`{"cadence":"once","run_at":"2026-01-01T00:00:00Z"}`), cadence.TaskTZ("UTC"), from, 5)) != 0 {
		t.Fatal("spent once")
	}
	p := BuiltinScheduledPresets()
	if len(p) != 4 {
		t.Fatal(p)
	}
	for _, v := range p {
		if !strings.Contains(v.Prompt, "---") {
			t.Fatal(v)
		}
		must(t, cadence.Validate(v.Schedule))
	}
	if p[0].ID != "ticket-followup-review" || p[1].ID != "weekly-security-scan" || p[2].ID != "weekly-code-review" {
		t.Fatal(p)
	}
}
func TestScheduledHTTPActualCRUDSourceOwnerBoundaryAndRoleOrder(t *testing.T) {
	f := scheduledHTTPSetup(t)
	base := "/api/v1/workspaces/ws/scheduled-tasks"
	v := scheduledTaskHTTP(t, f.call(t, "owner", "POST", base, `{"name":"  digest  ","prompt":"daily digest","provider":"shell","skill":"","workflow_id":""}`))
	if v.Name != "digest" || v.CreatedBy == nil || *v.CreatedBy != "owner" || v.NextRunAt == nil || v.Skill != nil || v.WorkflowID != nil {
		t.Fatal(v)
	}
	path := "/api/v1/scheduled-tasks/" + v.ID
	scheduledStatus(t, f.call(t, "bob", "PATCH", path, `{"destination":{"type":"email","to":"private@example.invalid"}}`), 403)
	scheduledStatus(t, f.call(t, "bob", "PATCH", path, `{"prompt":"other"}`), 403)
	got := scheduledTaskHTTP(t, f.call(t, "bob", "PATCH", path, `{"enabled":false,"prompt":"daily digest"}`))
	if got.Enabled || got.Prompt != "daily digest" {
		t.Fatal(got)
	}
	scheduledTaskHTTP(t, f.call(t, "owner", "PATCH", path, `{"prompt":"weekly","skill":"retained"}`))
	got = scheduledTaskHTTP(t, f.call(t, "owner", "PATCH", path, `{"skill":null,"model":null}`))
	if got.Skill != nil {
		t.Fatal(got)
	}
	scheduledTaskHTTP(t, f.call(t, "admin", "PATCH", path, `{"destination":{"type":"email","to":"private@example.invalid"}}`))
	scheduledStatus(t, f.call(t, "viewer", "GET", path, ""), 200)
	scheduledStatus(t, f.call(t, "viewer", "PATCH", path, `{}`), 403)
	scheduledStatus(t, f.call(t, "outsider", "GET", path, ""), 403)
	scheduledStatus(t, f.call(t, "denied", "GET", path, ""), 403)
	scheduledStatus(t, f.call(t, "outsider", "GET", "/api/v1/scheduled-tasks/missing", ""), 404)
	scheduledStatus(t, f.call(t, "outsider", "PATCH", path, `{"enabled":1}`), 422)
	head := f.call(t, "viewer", "HEAD", path, "")
	scheduledStatus(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal(head)
	}
	scheduledStatus(t, f.call(t, "owner", "DELETE", path, "not JSON"), 200)
	scheduledStatus(t, f.call(t, "owner", "GET", path, ""), 404)
}
func TestScheduledHTTPRealQueuedRunCancelAndDeleteFirstSettles(t *testing.T) {
	f := scheduledHTTPSetup(t)
	release := occupyPermits(f.s)
	defer release()
	v := serviceTask(t, f.o.Tasks)
	path := "/api/v1/scheduled-tasks/" + v.ID
	w := f.call(t, "owner", "POST", path+"/run", "not JSON")
	scheduledStatus(t, w, 200)
	var run ScheduledTaskRun
	must(t, json.Unmarshal(w.Body.Bytes(), &run))
	if run.Status != "running" {
		t.Fatal(run)
	}
	scheduledStatus(t, f.call(t, "owner", "POST", path+"/run", ""), 409)
	scheduledStatus(t, f.call(t, "viewer", "POST", "/api/v1/scheduled-tasks/runs/"+run.ID+"/cancel", ""), 403)
	scheduledStatus(t, f.call(t, "owner", "DELETE", path, ""), 200)
	if f.s.CancelRun(run.ID) {
		t.Fatal("execution outlived deletion")
	}
	if _, e := f.o.Tasks.Get(context.Background(), v.ID); e == nil {
		t.Fatal("row remained")
	}
	v = serviceTask(t, f.o.Tasks)
	w = f.call(t, "owner", "POST", "/api/v1/scheduled-tasks/"+v.ID+"/run", "")
	scheduledStatus(t, w, 200)
	must(t, json.Unmarshal(w.Body.Bytes(), &run))
	cancelPath := "/api/v1/scheduled-tasks/runs/" + run.ID + "/cancel"
	scheduledStatus(t, f.call(t, "owner", "POST", cancelPath, ""), 200)
	waitRun(t, f.o.Tasks, run.ID, "canceled")
	scheduledStatus(t, f.call(t, "owner", "POST", cancelPath, ""), 409)
}
func TestScheduledHTTPStoredReportCanonicalContainmentAndPrivacy(t *testing.T) {
	f := scheduledHTTPSetup(t)
	v := serviceTask(t, f.o.Tasks)
	run, e := f.o.Tasks.CreateRun(context.Background(), NewRun{TaskID: v.ID, WorkspaceID: "ws", Trigger: "manual"})
	must(t, e)
	path := "/api/v1/scheduled-tasks/runs/" + run.ID + "/report"
	scheduledStatus(t, f.call(t, "owner", "GET", path, ""), 404)
	root := filepath.Join(f.o.DataDir, "scheduled")
	must(t, os.MkdirAll(root, 0700))
	must(t, os.WriteFile(filepath.Join(root, "report.md"), []byte("# private report"), 0600))
	must(t, f.o.Tasks.FinishRun(context.Background(), run.ID, FinishRun{Status: "ok", ReportRel: pointer("report.md")}))
	w := f.call(t, "viewer", "GET", path, "")
	scheduledStatus(t, w, 200)
	if w.Body.String() != "# private report" || w.Header().Get("Content-Type") != "text/markdown; charset=utf-8" {
		t.Fatal(w)
	}
	scheduledStatus(t, f.call(t, "outsider", "GET", path, ""), 403)
	outside := filepath.Join(t.TempDir(), "outside.md")
	must(t, os.WriteFile(outside, []byte("private outside"), 0600))
	must(t, os.Symlink(outside, filepath.Join(root, "escape.md")))
	_, e = f.o.Tasks.store.Writer.Exec(`UPDATE scheduled_task_runs SET report_rel='escape.md' WHERE id=?`, run.ID)
	must(t, e)
	w = f.call(t, "owner", "GET", path, "")
	scheduledStatus(t, w, 403)
	if strings.Contains(w.Body.String(), "private outside") {
		t.Fatal("leak")
	}
}
func TestScheduledHTTPSourceConversionActualTriggerAndRollback(t *testing.T) {
	f := scheduledHTTPSetup(t)
	v := serviceTask(t, f.o.Tasks)
	_, e := f.o.Tasks.Update(context.Background(), v.ID, ScheduledTaskPatch{Destination: pointer(json.RawMessage(`{"type":"slack"}`))})
	must(t, e)
	w := f.call(t, "owner", "POST", "/api/v1/scheduled-tasks/"+v.ID+"/convert-to-workflow", `{"disable_task":true}`)
	scheduledStatus(t, w, 200)
	var ids struct {
		WorkflowID string  `json:"workflow_id"`
		TriggerID  *string `json:"trigger_id"`
	}
	must(t, json.Unmarshal(w.Body.Bytes(), &ids))
	if ids.TriggerID == nil {
		t.Fatal(w.Body.String())
	}
	wf, e := workflows.NewStore(f.o.Tasks.store).Get(context.Background(), ids.WorkflowID)
	must(t, e)
	if len(wf.Graph.Nodes) != 3 || len(wf.Graph.Edges) != 2 {
		t.Fatal(wf)
	}
	trigger, e := workflows.NewTriggersStore(f.o.Tasks.store).Get(context.Background(), *ids.TriggerID)
	must(t, e)
	if !trigger.Enabled || trigger.Kind != "schedule" || !strings.Contains(string(trigger.Spec), `"timezone":"UTC"`) {
		t.Fatal(trigger)
	}
	got, e := f.o.Tasks.Get(context.Background(), v.ID)
	must(t, e)
	if got.Enabled {
		t.Fatal("explicit disable")
	}
	v = serviceTask(t, f.o.Tasks)
	_, e = f.o.Tasks.store.Writer.Exec(`CREATE TRIGGER private_conversion_failure BEFORE INSERT ON workflow_triggers BEGIN SELECT RAISE(ABORT,'private trigger failure'); END`)
	must(t, e)
	w = f.call(t, "owner", "POST", "/api/v1/scheduled-tasks/"+v.ID+"/convert-to-workflow", `{}`)
	scheduledStatus(t, w, 500)
	got, e = f.o.Tasks.Get(context.Background(), v.ID)
	must(t, e)
	if !got.Enabled {
		t.Fatal("conversion failure paused original")
	}
	list, e := workflows.NewStore(f.o.Tasks.store).List(context.Background(), "ws")
	must(t, e)
	if len(list) != 1 {
		t.Fatal("half converted workflow remained", list)
	}
}
func TestScheduledHTTPExtractionRoutingAndRequiredDependencies(t *testing.T) {
	f := scheduledHTTPSetup(t)
	base := "/api/v1/workspaces/ws/scheduled-tasks"
	for _, tc := range []struct {
		body   string
		status int
	}{{`{}`, 422}, {`{"name":1}`, 422}, {`{"name":"x","name":"y"}`, 422}, {`{"name":`, 400}, {`{"name":"x","enabled":null}`, 422}, {`{"name":"x","max_retries":1.0}`, 422}, {`{"name":"x","schedule":null}`, 200}} {
		scheduledStatus(t, f.call(t, "owner", "POST", base, tc.body), tc.status)
	}
	scheduledStatus(t, f.call(t, "owner", "POST", base, `{"name":"x"}`, "Content-Type", "text/plain"), 415)
	scheduledStatus(t, f.call(t, "owner", "POST", base, `{"name":"`+strings.Repeat("a", 2*1024*1024)+`"}`), 413)
	scheduledStatus(t, f.call(t, "owner", "GET", base+"/", ""), 404)
	w := f.call(t, "owner", "PUT", base, "")
	scheduledStatus(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD,POST" {
		t.Fatal(w)
	}
	scheduledStatus(t, f.call(t, "outsider", "POST", "/api/v1/scheduled-tasks/preview", `{"schedule":{"cadence":"interval","every_min":5}}`), 200)
	for i := 0; i < 4; i++ {
		o := f.options
		switch i {
		case 0:
			o.Service = nil
		case 1:
			o.Resolve = nil
		case 2:
			o.Policy = nil
		case 3:
			var p *scheduledHTTPPolicy
			o.Policy = p
		}
		if h, e := NewScheduledHTTP(o); h != nil || e == nil {
			t.Fatal("missing required", i)
		}
	}
}

func TestScheduledHTTPWorkflowClearRefusedAndConversionDefaultRetainsSource(t *testing.T) {
	f := scheduledHTTPSetup(t)
	ctx := context.Background()
	wf, e := workflows.NewStore(f.o.Tasks.store).Create(ctx, "ws", "actual workflow", "", "", workflows.Graph{}, "owner")
	must(t, e)
	base := "/api/v1/workspaces/ws/scheduled-tasks"
	for _, body := range []string{`{"name":"missing","kind":"workflow"}`, `{"name":"missing","kind":"workflow","workflow_id":"missing"}`} {
		scheduledStatus(t, f.call(t, "owner", "POST", base, body), 400)
	}
	v := scheduledTaskHTTP(t, f.call(t, "owner", "POST", base, `{"name":"workflow task","kind":"workflow","workflow_id":"`+wf.ID+`"}`))
	path := "/api/v1/scheduled-tasks/" + v.ID
	scheduledStatus(t, f.call(t, "owner", "PATCH", path, `{"workflow_id":null}`), 400)
	got, e := f.o.Tasks.Get(ctx, v.ID)
	must(t, e)
	if got.WorkflowID == nil || *got.WorkflowID != wf.ID {
		t.Fatal(got)
	}
	scheduledStatus(t, f.call(t, "bob", "PATCH", path, `{"workflow_id":null}`), 403)
	// kind is immutable: the source update DTO ignores an unknown kind key.
	got = scheduledTaskHTTP(t, f.call(t, "owner", "PATCH", path, `{"kind":"agent_prompt","enabled":false}`))
	if got.Kind != "workflow" {
		t.Fatal(got)
	}
	v = serviceTask(t, f.o.Tasks)
	w := f.call(t, "owner", "POST", "/api/v1/scheduled-tasks/"+v.ID+"/convert-to-workflow", "ignored non-json", "Content-Type", "text/plain")
	scheduledStatus(t, w, 200)
	got, e = f.o.Tasks.Get(ctx, v.ID)
	must(t, e)
	if !got.Enabled {
		t.Fatal("default conversion unexpectedly disabled task")
	}
}
func TestScheduledHTTPGuardScopeThenFeatureAndBodyExtraction(t *testing.T) {
	f := scheduledHTTPSetup(t)
	called := 0
	denied := false
	f.options.Policy = NewScheduledHTTPPolicy(f.o.Tasks.store, func(*http.Request, auth.Context, string) error {
		called++
		if denied {
			return core.Error{Kind: core.Forbidden, Detail: "private credential guard"}
		}
		return nil
	})
	actualResolve := f.options.Resolve
	f.options.Resolve = func(r *http.Request) (auth.Context, error) {
		a, e := actualResolve(r)
		if e == nil {
			a.Scope = &auth.SessionScope{SessionID: "private"}
		}
		return a, e
	}
	var e error
	f.h, e = NewScheduledHTTP(f.options)
	must(t, e)
	denied = true
	w := f.call(t, "denied", "POST", "/api/v1/workspaces/ws/scheduled-tasks", `{"name":1}`)
	scheduledStatus(t, w, 403)
	if called != 1 || !strings.Contains(w.Body.String(), "private credential guard") {
		t.Fatal(w, called)
	}
	denied = false
	w = f.call(t, "denied", "POST", "/api/v1/workspaces/ws/scheduled-tasks", `{"name":1}`)
	scheduledStatus(t, w, 403)
	if called != 2 || !strings.Contains(w.Body.String(), "share token is scoped") {
		t.Fatal(w, called)
	}
	f.options.Resolve = actualResolve
	f.h, e = NewScheduledHTTP(f.options)
	must(t, e)
	w = f.call(t, "denied", "POST", "/api/v1/workspaces/ws/scheduled-tasks", `{"name":1}`)
	scheduledStatus(t, w, 403)
	if !strings.Contains(w.Body.String(), "requires scheduled_tasks:edit") {
		t.Fatal(w)
	}
}
func TestScheduledHTTPReportReadErrorsAndAllReadBindings(t *testing.T) {
	f := scheduledHTTPSetup(t)
	v := serviceTask(t, f.o.Tasks)
	for _, path := range []string{"/api/v1/workspaces/ws/scheduled-tasks", "/api/v1/scheduled-tasks/presets", "/api/v1/scheduled-tasks/" + v.ID, "/api/v1/scheduled-tasks/" + v.ID + "/runs"} {
		get := f.call(t, "owner", "GET", path, "")
		head := f.call(t, "owner", "HEAD", path, "")
		scheduledStatus(t, get, 200)
		scheduledStatus(t, head, 200)
		if head.Body.Len() != 0 || head.Header().Get("Content-Length") != get.Header().Get("Content-Length") {
			t.Fatal(path, head)
		}
	}
	run, e := f.o.Tasks.CreateRun(context.Background(), NewRun{TaskID: v.ID, WorkspaceID: "ws", Trigger: "manual"})
	must(t, e)
	must(t, f.o.Tasks.FinishRun(context.Background(), run.ID, FinishRun{Status: "ok", ReportRel: pointer("missing.md")}))
	path := "/api/v1/scheduled-tasks/runs/" + run.ID + "/report"
	scheduledStatus(t, f.call(t, "owner", "GET", path, ""), 500)
	root := filepath.Join(f.o.DataDir, "scheduled")
	must(t, os.MkdirAll(root, 0700))
	scheduledStatus(t, f.call(t, "owner", "GET", path, ""), 404)
	must(t, os.WriteFile(filepath.Join(root, "missing.md"), []byte{0xff}, 0600))
	scheduledStatus(t, f.call(t, "owner", "GET", path, ""), 500)
	must(t, os.WriteFile(filepath.Join(root, "missing.md"), []byte("# report"), 0600))
	get := f.call(t, "owner", "GET", path, "")
	head := f.call(t, "owner", "HEAD", path, "")
	scheduledStatus(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != get.Header().Get("Content-Length") {
		t.Fatal(head)
	}
}
