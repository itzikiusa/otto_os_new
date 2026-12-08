package workflowhttp

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/usage/budget"
	"otto/internal/usage/reportmodel"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

type emptySpend struct{}

func (emptySpend) SessionTotals(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	return []reportmodel.SessionTotals{}, nil
}
func (emptySpend) SessionTotalsForBudget(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	return []reportmodel.SessionTotals{}, nil
}
func (emptySpend) SessionTotalsBackground(context.Context, uint32, bool) ([]reportmodel.SessionTotals, bool) {
	return []reportmodel.SessionTotals{}, true
}

type testGitRepoLocator struct {
	store *gitservice.Store
	opts  *gitservice.Options
}

func (l *testGitRepoLocator) ListAllRepos(ctx context.Context) ([]RepoRef, error) {
	rows, err := l.store.ListAllRepos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RepoRef, len(rows))
	for i := range rows {
		out[i] = RepoRef{ID: rows[i].ID, Name: rows[i].Name, Path: rows[i].Path}
	}
	return out, nil
}

func (l *testGitRepoLocator) CommonDir(ctx context.Context, path string) (string, error) {
	var opts gitservice.Options
	if l.opts != nil {
		opts = *l.opts
	}
	local := gitservice.New(path, opts)
	defer local.Close()
	return local.RunRead(ctx, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"})
}

type fixture struct {
	h            *Handler
	o            Options
	db           *state.Store
	ws           string
	owner, other identity.User
	dir          string
	service      *workflows.Service
	store        *workflows.Store
	gitStore     *gitservice.Store
	gitOpts      gitservice.Options
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	db, e := workflowHTTPFeatureOpen(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	users := identity.New(db)
	owner, e := users.Create(ctx, "owner", "unused", "Owner", false)
	if e != nil {
		t.Fatal(e)
	}
	other, e := users.Create(ctx, "other", "unused", "Other", false)
	if e != nil {
		t.Fatal(e)
	}
	for _, u := range []identity.User{owner, other} {
		if e = access.NewGrantsRepo(db).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Workflows, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	wsrepo := workspaces.New(db)
	ws, e := wsrepo.Create(ctx, "private", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(128)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	budgets, e := budget.New(db, emptySpend{})
	if e != nil {
		t.Fatal(e)
	}
	store := workflows.NewStore(db)
	triggers := workflows.NewTriggersStore(db)
	progress := workflows.NewProgressStore(db)
	dir := t.TempDir()
	svc, e := workflows.NewService(workflows.ServiceOptions{Store: store, Triggers: triggers, Progress: progress, Workspaces: wsrepo, Budget: budgets, Events: bus, DataDir: dir, Lifecycle: ctx, MaxParallelRuns: 1})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(svc.Close)
	gitStore := gitservice.NewStore(db)
	f := &fixture{db: db, ws: ws.ID, owner: owner, other: other, dir: dir, service: svc, store: store, gitStore: gitStore}
	f.o = Options{Store: store, Triggers: triggers, Progress: progress, Service: svc, Workspaces: wsrepo, RepoLocator: &testGitRepoLocator{store: f.gitStore, opts: &f.gitOpts}, DataDir: dir, Events: bus, Policy: NewPolicy(db), Resolve: func(r *http.Request) (auth.Context, error) {
		u := owner
		if r.Header.Get("X-User") == "other" {
			u = other
		}
		a := auth.Context{RealUser: u, EffectiveUser: u}
		if r.Header.Get("X-Agent") != "" {
			id := r.Header.Get("X-Agent")
			a.ManagedSessionID = &id
		}
		return a, nil
	}}
	f.h, e = New(f.o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(f.h.Close)
	return f
}
func req(t *testing.T, f *fixture, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	if w.Code != 200 {
		t.Fatalf("HTTP %d %s", w.Code, w.Body.String())
	}
	var out T
	if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
		t.Fatal(e)
	}
	return out
}
func create(t *testing.T, f *fixture) workflows.Workflow {
	return decode[workflows.Workflow](t, req(t, f, "POST", "/workspaces/"+f.ws+"/workflows", `{"name":"  Utility  ","graph":{"nodes":[{"id":"start","kind":"manual_trigger"},{"id":"patch","kind":"transform","params":{"json":{"ok":true}}},{"id":"log","kind":"log"}],"edges":[{"id":"a","source":"start","target":"patch"},{"id":"b","source":"patch","target":"log"}]}}`))
}
func settled(t *testing.T, f *fixture, id string) workflows.WorkflowRun {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		r, e := f.store.GetRun(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		if r.Status == workflows.RunSuccess || r.Status == workflows.RunError || r.Status == workflows.RunCanceled {
			return r
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("run did not settle")
	return workflows.WorkflowRun{}
}
func TestActualCRUDVersionsAndUtilityHTTP(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	if wf.Name != "Utility" {
		t.Fatal(wf)
	}
	edited := decode[workflows.Workflow](t, req(t, f, "PATCH", "/workflows/"+wf.ID, `{"instructions":"rule"}`))
	if edited.Version != 2 {
		t.Fatal(edited)
	}
	versions := decode[[]workflows.WorkflowVersionSummary](t, req(t, f, "GET", "/workflows/"+wf.ID+"/versions?summary=true&limit=1", ""))
	if len(versions) != 1 || versions[0].Version != 2 {
		t.Fatal(versions)
	}
	restored := decode[workflows.Workflow](t, req(t, f, "POST", "/workflows/"+wf.ID+"/versions/1/restore", `{}`))
	if restored.Version != 3 || restored.Instructions != "" {
		t.Fatal(restored)
	}
	run := decode[workflows.WorkflowRun](t, req(t, f, "POST", "/workflows/"+wf.ID+"/run", `{"input":{"origin_workspace_id":"evil","channel":"slack","msg":"go"}}`))
	final := settled(t, f, run.ID)
	if final.Status != workflows.RunSuccess || strings.Contains(string(final.Input), "evil") {
		t.Fatal(final)
	}
	detail := decode[workflows.WorkflowRun](t, req(t, f, "GET", "/workflow-runs/"+run.ID, ""))
	if detail.ContextDir == nil {
		t.Fatal("missing actual files", detail)
	}
	full := decode[map[string]any](t, req(t, f, "GET", "/workflow-runs/"+run.ID+"/progress", ""))
	if full["changed"] != true {
		t.Fatal(full)
	}
	runs := decode[[]json.RawMessage](t, req(t, f, "GET", "/workflows/"+wf.ID+"/runs?summary=true", ""))
	if len(runs) != 1 {
		t.Fatal(runs)
	}
}
func TestAuthRoleHumanAndReadOnlyOrdering(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	for _, path := range []string{"/workflows/" + wf.ID, "/workflows/" + wf.ID + "/runs"} {
		w := req(t, f, "GET", path, "", "X-User", "other")
		if w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := req(t, f, "PATCH", "/workflows/missing", `{"graph":{"nodes":[],"edges":[]}}`, "X-Agent", "gone")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{"/workflows/" + wf.ID + "/validate", "/workflows/" + wf.ID + "/triggers/preview"} {
		w = req(t, f, "POST", path, `{}`, "X-Agent", "gone")
		if w.Code != 403 || !strings.Contains(w.Body.String(), "read-only") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w = req(t, f, "POST", "/workflow-runs/missing/approve", `{"node_id":"gate","approved":true}`, "X-Agent", "gone")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestRawExtractionAndUnclaimedRoutes(t *testing.T) {
	f := setup(t)
	path := "/workspaces/" + f.ws + "/workflows"
	w := req(t, f, "POST", path, `{"name":false,"later":[`)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "name") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req(t, f, "POST", path, `{"name":"a","graph":`)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{"/workspaces/" + f.ws + "/workflows/generate/unknown", "/workflow-runs/x/unknown", "/workflows/", "/scheduled-tasks/x/convert-to-workflow"} {
		if f.h.Handles(httptest.NewRequest("POST", "/api/v1"+path, nil)) {
			t.Fatal("claimed", path)
		}
	}
	if _, e := New(Options{}); e == nil {
		t.Fatal("missing deps accepted")
	}
	w = req(t, f, "POST", "/workflows/templates", `{}`)
	if w.Code != 405 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestWebhookTokenAndUntrustedInput(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	tr := decode[workflows.WorkflowTrigger](t, req(t, f, "POST", "/workflows/"+wf.ID+"/triggers", `{"kind":"webhook","spec":{}}`))
	var spec map[string]any
	if e := json.Unmarshal(tr.Spec, &spec); e != nil {
		t.Fatal(e)
	}
	token, _ := spec["token"].(string)
	if len(token) != 64 {
		t.Fatal(spec)
	}
	r := decode[workflows.WorkflowRun](t, req(t, f, "POST", "/workflows/"+wf.ID+"/webhook/"+token, `{"repo_id":"arbitrary","origin_workspace_id":"evil","working_directory":"/etc","ok":true}`))
	got := settled(t, f, r.ID)
	if strings.Contains(string(got.Input), "arbitrary") || strings.Contains(string(got.Input), "evil") || strings.Contains(string(got.Input), "/etc") {
		t.Fatal(string(got.Input))
	}
	w := req(t, f, "POST", "/workflows/"+wf.ID+"/webhook/bad", `{}`)
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req(t, f, "POST", "/workflows/"+wf.ID+"/triggers", `{"kind":"event","spec":{"event_kind":"workflow_run_updated"}}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "recursively") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestWebhookSavedTriggerKeepsQueuedApprovalAndRejectsOverlap(t *testing.T) {
	f := setup(t)
	wf := decode[workflows.Workflow](t, req(t, f, "POST", "/workspaces/"+f.ws+"/workflows",
		`{"name":"No-send webhook","graph":{"nodes":[{"id":"gate","kind":"human_approval"}],"edges":[]}}`))
	tr := decode[workflows.WorkflowTrigger](t, req(t, f, "POST", "/workflows/"+wf.ID+"/triggers",
		`{"kind":"webhook","spec":{"token":"fixture-webhook"}}`))
	hook := "/workflows/" + wf.ID + "/webhook/fixture-webhook"
	sub := f.o.Events.Subscribe()
	defer sub.Close()
	run := decode[workflows.WorkflowRun](t, req(t, f, "POST", hook, `{"message":"fixture"}`))
	if tr.WorkflowID != wf.ID || run.CreatedBy != nil || run.WorkflowVersion == nil || *run.WorkflowVersion != wf.Version {
		t.Fatalf("webhook lost saved version or starter authority: %v", run)
	}
	w := req(t, f, "POST", hook, `{"message":"duplicate"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "already in progress") {
		t.Fatal(w.Code, w.Body.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		event, err := sub.Recv(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if update, ok := event.(events.WorkflowRunUpdated); ok && update.RunID == run.ID && update.WaitingApproval {
			break
		}
	}
	denied := req(t, f, "GET", "/workflow-runs/"+run.ID, "", "X-User", "other")
	if denied.Code != http.StatusForbidden {
		t.Fatal(denied.Code, denied.Body.String())
	}
	runs := decode[[]workflows.WorkflowRun](t, req(t, f, "GET", "/workflows/"+wf.ID+"/runs", ""))
	if len(runs) != 1 || runs[0].ID != run.ID || !strings.Contains(string(runs[0].Input), "fixture") {
		t.Fatalf("duplicate or altered durable webhook run: %v", runs)
	}
}

func TestRunFilesContainmentLimitsAndCursor(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	r, e := f.store.CreateRun(context.Background(), wf.ID, f.ws, nil, &f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(f.dir, "workflow-context", r.ID)
	if e = os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	for name, body := range map[string][]byte{"a.md": []byte("actual"), "large.md": []byte(strings.Repeat("a", 400*1024+1)), "binary": {0, 1}, ".env": []byte("secret")} {
		if e = os.WriteFile(filepath.Join(dir, name), body, 0600); e != nil {
			t.Fatal(e)
		}
	}
	outside := t.TempDir()
	if e = os.Symlink(outside, filepath.Join(dir, "escape")); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"../x", "/etc/passwd", "escape"} {
		w := req(t, f, "GET", "/workflow-runs/"+r.ID+"/context/read?path="+p, "")
		if w.Code != 400 {
			t.Fatal(p, w.Code, w.Body.String())
		}
	}
	w := req(t, f, "GET", "/workflow-runs/"+r.ID+"/context/read?path=.env", "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	v := decode[map[string]any](t, req(t, f, "GET", "/workflow-runs/"+r.ID+"/context/read?path=large.md", ""))
	if v["truncated"] != true || len(v["content"].(string)) != 400*1024 {
		t.Fatal(v["truncated"])
	}
	w = req(t, f, "GET", "/workflow-runs/"+r.ID+"/checkpoints?cursor=broken", "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSourceExactRestartAndQueryErrors(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	w := req(t, f, "PATCH", "/workflows/"+wf.ID, `{"on_restart":"bogus"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "on_restart must be 'resume' or 'fail', got 'bogus'") {
		t.Fatal(w.Code, w.Body.String())
	}
	// serde_urlencoded ignores malformed unknown escapes; known integer diagnostics distinguish empty/range.
	for _, q := range []string{"unknown=%qq", "limit=+1"} {
		w = req(t, f, "GET", "/workflows/"+wf.ID+"/versions?"+q, "")
		if q == "unknown=%qq" && w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w = req(t, f, "GET", "/workflows/"+wf.ID+"/versions?limit=", "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "cannot parse integer from empty string") {
		t.Fatal(w.Code, w.Body.String())
	}
	r, e := f.store.CreateRun(context.Background(), wf.ID, f.ws, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	w = req(t, f, "GET", "/workflow-runs/"+r.ID+"/checkpoints?limit=18446744073709551615", "")
	if w.Code != 200 {
		t.Fatal("usize full range must clamp after extraction", w.Code, w.Body.String())
	}
}
func TestSourceNullWebhookTokenRegeneratedAndUnicodeMalformedBody(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	tr := decode[workflows.WorkflowTrigger](t, req(t, f, "POST", "/workflows/"+wf.ID+"/triggers", `{"kind":"webhook","spec":{"token":null}}`))
	var spec map[string]any
	_ = json.Unmarshal(tr.Spec, &spec)
	token, _ := spec["token"].(string)
	if len(token) != 64 {
		t.Fatal("source null isn't a string", spec)
	}
	r := decode[workflows.WorkflowRun](t, req(t, f, "POST", "/workflows/"+wf.ID+"/webhook/"+token, `"\ud800"`))
	if string(r.Input) != "{}" {
		t.Fatal("invalid source JSON must fall back to null object", string(r.Input))
	}
}
func TestApprovalActualPendingGateAndReplayConflict(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	r, e := f.store.CreateRun(context.Background(), wf.ID, f.ws, nil, &f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	nodes := []workflows.NodeRunState{{NodeID: "gate", Status: workflows.NodeRunning}}
	if _, e = f.store.UpdateRun(context.Background(), r.ID, workflows.RunRunning, nodes, nil, false); e != nil {
		t.Fatal(e)
	}
	if e = f.db.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE workflow_runs SET waiting_approval=1,approval_node_id='gate' WHERE id=?", r.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	v := decode[map[string]any](t, req(t, f, "POST", "/workflow-runs/"+r.ID+"/approve", `{"node_id":"gate","approved":false}`))
	if v["approved"] != false || v["rejected_by"] != f.owner.ID {
		t.Fatal(v)
	}
	w := req(t, f, "POST", "/workflow-runs/"+r.ID+"/approve", `{"node_id":"gate","approved":true}`)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestCancelAnnouncesOnePersistedCASWinner(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	r, e := f.store.CreateRun(context.Background(), wf.ID, f.ws, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	sub := f.o.Events.Subscribe()
	defer sub.Close()
	for i := 0; i < 2; i++ {
		got := decode[workflows.WorkflowRun](t, req(t, f, "POST", "/workflow-runs/"+r.ID+"/cancel", `{}`))
		if got.Status != workflows.RunCanceled {
			t.Fatal(got)
		}
	}
	n := 0
	for {
		event, e := sub.TryRecv()
		if e != nil {
			break
		}
		if event, ok := event.(events.WorkflowRunUpdated); ok && event.RunID == r.ID {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("wanted exactly1 source CAS cancel announcement, got%d", n)
	}
}
func TestManagedWritableSessionGraphNullMetadataAndScope(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	// Actual typed session repository; creating a row launches no process.
	s, e := sessionsrepo.New(f.db).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.ws, Kind: sessionmodel.Agent, Provider: "claude", Title: "fixture", CWD: f.dir, CreatedBy: f.owner.ID, Meta: json.RawMessage(`null`)})
	if e != nil {
		t.Fatal(e)
	}
	w := req(t, f, "PATCH", "/workflows/"+wf.ID, `{"name":"renamed"}`, "X-Agent", s.ID)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req(t, f, "PATCH", "/workflows/"+wf.ID, `{"graph":{}}`, "X-Agent", s.ID)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "cannot change a workflow's graph") {
		t.Fatal(w.Code, w.Body.String())
	}
	o := f.o
	o.Resolve = func(*http.Request) (auth.Context, error) {
		return auth.Context{EffectiveUser: f.owner, RealUser: f.owner, MCPOnly: true}, nil
	}
	h, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/workflows/templates", nil))
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestFeatureAndWorkspaceAxesStayIndependent(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	ctx := context.Background()
	if e := f.o.Workspaces.SetMember(ctx, f.ws, f.other.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	// Viewer may validate only when they also have Workflows Edit (source POST capability).
	v := decode[map[string]any](t, req(t, f, "POST", "/workflows/"+wf.ID+"/validate", `{}`, "X-User", "other"))
	if v["valid"] != true {
		t.Fatal(v)
	}
	if e := access.NewGrantsRepo(f.db).SetGrants(ctx, f.other.ID, []access.Grant{{Feature: access.Workflows, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w := req(t, f, "POST", "/workflows/"+wf.ID+"/validate", `{}`, "X-User", "other")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "workflows:edit") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := access.NewGrantsRepo(f.db).SetGrants(ctx, f.other.ID, nil); e != nil {
		t.Fatal(e)
	}
	w = req(t, f, "GET", "/workflows/node-types", "", "X-User", "other")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req(t, f, "GET", "/workflows/templates", "", "X-User", "other")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestRegisteredLocationAnyWorkspaceWithoutGitCapability(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	otherWS, e := f.o.Workspaces.Create(ctx, "other", t.TempDir(), f.other.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := t.TempDir()
	repo, e := f.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: otherWS.ID, Name: "otherrepo", Path: path})
	if e != nil {
		t.Fatal(e)
	}
	ws, e := f.o.Workspaces.Get(ctx, f.ws)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(map[string]any{"repo_id": repo.ID, "working_directory": filepath.Join(path, "new-child")})
	if e = f.h.location(ctx, ws, raw, false); e != nil {
		t.Fatal("source permits registered any workspace without separate GitView", e)
	}
	for _, raw := range []string{`{"repo_id":"missing"}`, `{"working_directory":"relative"}`, `{"repos":[{"repo":"missing","name":"branch"}]}`} {
		if e = f.h.location(ctx, ws, json.RawMessage(raw), false); e == nil {
			t.Fatal("unregistered source location accepted", raw)
		}
	}
}
func TestSupportedRegistryHas33ExactMethods(t *testing.T) {
	f := setup(t)
	if len(f.h.routes) != 33 {
		t.Fatal(len(f.h.routes))
	}
	const inbox = "/api/v1/workspaces/{wid}/workflow-runs"
	inboxRoutes := 0
	for _, r := range f.h.routes {
		if !f.h.Handles(httptest.NewRequest(r.method, strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(r.path, "{id}", "run"), "{wid}", f.ws), "{token}", "token"), nil)) {
			t.Fatal(r)
		}
		if r.path == inbox {
			if r.method != http.MethodGet || r.public {
				t.Fatalf("Recent Inbox must be an authenticated GET: %+v", r)
			}
			inboxRoutes++
		}
	}
	if inboxRoutes != 1 {
		t.Fatalf("registered %d Recent Inbox routes, want one", inboxRoutes)
	}

	path := "/workspaces/" + f.ws + "/workflow-runs?limit=30"
	get := req(t, f, http.MethodGet, path, "")
	head := req(t, f, http.MethodHead, path, "")
	if get.Code != http.StatusOK || head.Code != http.StatusOK || head.Body.Len() != 0 ||
		get.Header().Get("Content-Length") == "" || head.Header().Get("Content-Length") != get.Header().Get("Content-Length") {
		t.Fatalf("Recent Inbox GET=%d HEAD=%d content length=%q/%q body=%q",
			get.Code, head.Code, get.Header().Get("Content-Length"), head.Header().Get("Content-Length"), head.Body.String())
	}
	rejected := req(t, f, http.MethodPost, path, "{}")
	if rejected.Code != http.StatusMethodNotAllowed || rejected.Header().Get("Allow") != "GET,HEAD" {
		t.Fatalf("Recent Inbox POST=%d Allow=%q", rejected.Code, rejected.Header().Get("Allow"))
	}
}

func TestConcurrentWebhookIdleAdmissionAndRequestLifetime(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	wf, e := f.store.Create(ctx, f.ws, "Backoff", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "bad", Kind: "condition", Params: json.RawMessage(`{"expr":"1 / 0"}`), Retry: &workflows.RetryPolicy{MaxAttempts: 2, BackoffMS: 1000, Factor: 1}}}}, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	tr := decode[workflows.WorkflowTrigger](t, req(t, f, "POST", "/workflows/"+wf.ID+"/triggers", `{"kind":"webhook","spec":{"token":"private"}}`))
	_ = tr
	responses := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		go func() { responses <- req(t, f, "POST", "/workflows/"+wf.ID+"/webhook/private", `{}`) }()
	}
	codes := map[int]int{}
	id := ""
	for i := 0; i < 2; i++ {
		w := <-responses
		codes[w.Code]++
		if w.Code == 200 {
			v := decode[workflows.WorkflowRun](t, w)
			id = v.ID
		}
	}
	if codes[200] != 1 || codes[409] != 1 {
		t.Fatal(codes)
	}
	got := decode[workflows.WorkflowRun](t, req(t, f, "POST", "/workflow-runs/"+id+"/cancel", `{}`))
	if got.Status != workflows.RunCanceled {
		t.Fatal(got)
	}
	// Admission borrows request cancellation only until commit; actual work outlives it.
	wf = create(t, f)
	request, cancel := context.WithCancel(ctx)
	r := httptest.NewRequest("POST", "/api/v1/workflows/"+wf.ID+"/run", strings.NewReader(`{}`)).WithContext(request)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	run := decode[workflows.WorkflowRun](t, w)
	cancel()
	if final := settled(t, f, run.ID); final.Status != workflows.RunSuccess {
		t.Fatal(final)
	}
}
func TestNonObjectSessionMetadataIsWritableSourceBinding(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	s, e := sessionsrepo.New(f.db).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.ws, Kind: sessionmodel.Agent, Provider: "claude", Title: "fixture", CWD: f.dir, CreatedBy: f.owner.ID, Meta: json.RawMessage(`[]`)})
	if e != nil {
		t.Fatal(e)
	}
	w := req(t, f, "PATCH", "/workflows/"+wf.ID, `{"name":"allowed"}`, "X-Agent", s.ID)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestCursorRejectsNoncanonicalWhitespaceAndBindsRun(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	r, e := f.store.CreateRun(context.Background(), wf.ID, f.ws, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(map[string]any{"run": r.ID, "generation": 0, "after": 0})
	valid := base64.RawURLEncoding.EncodeToString(raw)
	for _, c := range []string{valid + "\n", base64.RawURLEncoding.EncodeToString([]byte(`{"run":"other","generation":0,"after":0}`)), base64.RawURLEncoding.EncodeToString([]byte(`{"run":"` + r.ID + `","generation":-1,"after":0}`))} {
		w := req(t, f, "GET", "/workflow-runs/"+r.ID+"/checkpoints?cursor="+url.QueryEscape(c), "")
		if w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
func TestBodyCapsOptionalExtractionAndUTF8FileCaps(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	w := req(t, f, "POST", "/workspaces/"+f.ws+"/workflows", "")
	if w.Code != 415 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req(t, f, "POST", "/workspaces/"+f.ws+"/workflows", strings.Repeat("x", 2*1024*1024+1))
	if w.Code != 413 {
		t.Fatal(w.Code)
	}
	w = req(t, f, "POST", "/workflows/"+wf.ID+"/versions/1/restore", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	r, e := f.store.CreateRun(context.Background(), wf.ID, f.ws, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(f.dir, "workflow-context", r.ID)
	if e = os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "unicode.md"), []byte(strings.Repeat("é", 205000)), 0600); e != nil {
		t.Fatal(e)
	}
	v := decode[fileRead](t, req(t, f, "GET", "/workflow-runs/"+r.ID+"/context/read?path=unicode.md", ""))
	if len(v.Content) > 400*1024 || !utf8.ValidString(v.Content) || !v.Truncated {
		t.Fatal(len(v.Content), v.Truncated)
	}
	if e = syscall.Mkfifo(filepath.Join(dir, "pipe"), 0600); e != nil {
		t.Fatal(e)
	}
	w = req(t, f, "GET", "/workflow-runs/"+r.ID+"/context/read?path=pipe", "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSourceRouterGuardsBeforeMethodFallbackAndScratch(t *testing.T) {
	f := setup(t)
	o := f.o
	o.Resolve = func(*http.Request) (auth.Context, error) { return auth.Context{}, core.Error{Kind: core.Unauthorized} }
	h, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/v1/workflows/templates", nil))
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, id := range []string{"scratch", "scr%61tch"} {
		w = req(t, f, "POST", "/workspaces/"+id+"/workflows", `{"name":"must not persist"}`)
		if w.Code != 404 {
			t.Fatal(id, w.Code, w.Body.String())
		}
	}
	ctx := context.Background()
	if e = access.NewGrantsRepo(f.db).SetGrants(ctx, f.other.ID, []access.Grant{{Feature: access.Workflows, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if e = f.o.Workspaces.SetMember(ctx, f.ws, f.other.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	wf := create(t, f)
	// Source policy.rs uses method==GET for this family, HEAD therefore needs Edit.
	w = req(t, f, "HEAD", "/workflows/"+wf.ID, "", "X-User", "other")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestTemplatesAlwaysUseViewAndTriggerValueOrder(t *testing.T) {
	f := setup(t)
	if e := access.NewGrantsRepo(f.db).SetGrants(context.Background(), f.other.ID, []access.Grant{{Feature: access.Workflows, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w := req(t, f, "HEAD", "/workflows/templates", "", "X-User", "other")
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req(t, f, "POST", "/workflows/templates", `{}`, "X-User", "other")
	if w.Code != 405 {
		t.Fatal(w.Code, w.Body.String())
	}
	wf := create(t, f)
	tr := decode[workflows.WorkflowTrigger](t, req(t, f, "POST", "/workflows/"+wf.ID+"/triggers", `{"kind":"webhook","spec":{"z":1,"a":2,"token":"private"}}`))
	if string(tr.Spec) != `{"z":1,"a":2,"token":"private"}` {
		t.Fatal("source preserve_order spec changed", string(tr.Spec))
	}
}

func TestOtherRegisteredHandlersUseActualPersistedRows(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	ctx := context.Background()
	templates := decode[[]workflows.Template](t, req(t, f, "GET", "/workflows/templates", ""))
	if len(templates) != 8 {
		t.Fatal(len(templates))
	}
	catalog := decode[[]workflows.NodeTypeSpec](t, req(t, f, "GET", "/workflows/node-types", ""))
	if len(catalog) != 26 {
		t.Fatal(len(catalog))
	}
	created := decode[workflows.Workflow](t, req(t, f, "POST", "/workspaces/"+f.ws+"/workflows/from-template", `{"template_id":"`+templates[0].ID+`"}`))
	if created.Instructions != templates[0].Instructions || len(created.Graph.Nodes) != len(templates[0].Graph.Nodes) {
		t.Fatal(created)
	}
	all := decode[[]workflows.Workflow](t, req(t, f, "GET", "/workspaces/"+f.ws+"/workflows", ""))
	if len(all) != 2 {
		t.Fatal(all)
	}
	version := decode[workflows.WorkflowVersion](t, req(t, f, "GET", "/workflows/"+wf.ID+"/versions/1", ""))
	if version.Version != 1 || len(version.Graph.Nodes) != 3 {
		t.Fatal(version)
	}
	preview := decode[map[string]any](t, req(t, f, "POST", "/workflows/"+wf.ID+"/triggers/preview", `{"kind":"schedule","spec":{"cadence":"interval","every_min":5,"timezone":"UTC"}}`))
	if len(preview["next_fire_times"].([]any)) != 5 {
		t.Fatal(preview)
	}
	tr := decode[workflows.WorkflowTrigger](t, req(t, f, "POST", "/workflows/"+wf.ID+"/triggers", `{"kind":"webhook","spec":{"token":"actual"}}`))
	tr = decode[workflows.WorkflowTrigger](t, req(t, f, "PATCH", "/workflow-triggers/"+tr.ID, `{"enabled":false}`))
	if tr.Enabled {
		t.Fatal(tr)
	}
	rows := decode[[]workflows.WorkflowTrigger](t, req(t, f, "GET", "/workflows/"+wf.ID+"/triggers", ""))
	if len(rows) != 1 || rows[0].Enabled {
		t.Fatal(rows)
	}
	if w := req(t, f, "DELETE", "/workflow-triggers/"+tr.ID, ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	run := decode[workflows.WorkflowRun](t, req(t, f, "POST", "/workflows/"+wf.ID+"/run", `{}`))
	_ = settled(t, f, run.ID)
	node := decode[map[string]json.RawMessage](t, req(t, f, "GET", "/workflow-runs/"+run.ID+"/nodes/patch", ""))
	if len(node["detail_version"]) == 0 || !strings.Contains(string(node["body"]), `"ok":true`) {
		t.Fatal(node)
	}
	cp := workflows.WorkflowCheckpoint{NodeID: "loop:1:0", LoopID: "loop", Iteration: 1, Kind: "log", Status: workflows.NodeSuccess, Input: json.RawMessage(`null`), Output: json.RawMessage(`{"actual":true}`), UpdatedAt: chronotime.Now(), Logs: []string{}}
	if e := f.store.SaveCheckpoint(ctx, run.ID, cp); e != nil {
		t.Fatal(e)
	}
	detail := decode[map[string]json.RawMessage](t, req(t, f, "GET", "/workflow-runs/"+run.ID+"/checkpoints/loop:1:0", ""))
	if !strings.Contains(string(detail["body"]), "actual") {
		t.Fatal(detail)
	}
	page := decode[map[string]any](t, req(t, f, "GET", "/workflow-runs/"+run.ID+"/checkpoints?limit=1", ""))
	if len(page["items"].([]any)) != 1 {
		t.Fatal(page)
	}
	browse := decode[fileBrowse](t, req(t, f, "GET", "/workflow-runs/"+run.ID+"/context/browse", ""))
	if len(browse.Entries) == 0 || browse.Path != "" {
		t.Fatal(browse)
	}
	_ = decode[[]workflows.ActiveWorkflowRun](t, req(t, f, "GET", "/workspaces/"+f.ws+"/workflow-runs/active", ""))
	bad, e := f.store.Create(ctx, f.ws, "retry", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "bad", Kind: "condition", Params: json.RawMessage(`{"expr":"1 / 0"}`)}}}, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	attempt := decode[workflows.WorkflowRun](t, req(t, f, "POST", "/workflows/"+bad.ID+"/run", `{}`))
	if got := settled(t, f, attempt.ID); got.Status != workflows.RunError {
		t.Fatal(got)
	}
	retry := decode[workflows.WorkflowRun](t, req(t, f, "POST", "/workflow-runs/"+attempt.ID+"/retry-node", `{"node_id":"bad"}`))
	if retry.ID != attempt.ID {
		t.Fatal(retry)
	}
	if got := settled(t, f, retry.ID); got.Status != workflows.RunError {
		t.Fatal(got)
	}
	if w := req(t, f, "DELETE", "/workflows/"+created.ID, ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestRequiredDependenciesAndClosedAdmission(t *testing.T) {
	f := setup(t)
	cases := []func(*Options){func(o *Options) { o.Store = nil }, func(o *Options) { o.Triggers = nil }, func(o *Options) { o.Progress = nil }, func(o *Options) { o.Service = nil }, func(o *Options) { o.Workspaces = nil }, func(o *Options) { o.RepoLocator = nil }, func(o *Options) { o.Events = nil }, func(o *Options) { o.Policy = nil }, func(o *Options) { var p *policy; o.Policy = p }, func(o *Options) { o.Resolve = nil }, func(o *Options) { o.DataDir = "" }, func(o *Options) { o.Store = workflows.NewStore(f.db) }}
	for i, change := range cases {
		o := f.o
		change(&o)
		if _, e := New(o); e == nil {
			t.Fatal("required/mismatched dependency accepted", i)
		}
	}
	f.h.Close()
	w := req(t, f, "POST", "/workspaces/"+f.ws+"/workflows", `{"name":"late"}`)
	if w.Code != 502 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestPreviewDoesNotPersistAndTriggerAuthorRules(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	ctx := context.Background()
	if e := f.o.Workspaces.SetMember(ctx, f.ws, f.other.ID, workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	before, e := f.o.Triggers.List(ctx, wf.ID)
	if e != nil {
		t.Fatal(e)
	}
	o := f.o
	o.Now = func() time.Time { return time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC) }
	h, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	r := httptest.NewRequest("POST", "/api/v1/workflows/"+wf.ID+"/triggers/preview", strings.NewReader(`{"kind":"schedule","spec":{"cadence":"interval","every_min":5}}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	v := decode[map[string]any](t, w)
	times := v["next_fire_times"].([]any)
	if len(times) != 5 || times[0] != "2026-10-23T00:05:00+00:00" {
		t.Fatal(v)
	}
	after, e := f.o.Triggers.List(ctx, wf.ID)
	if e != nil || len(before) != len(after) {
		t.Fatal(after, e)
	}
	tr := decode[workflows.WorkflowTrigger](t, req(t, f, "POST", "/workflows/"+wf.ID+"/triggers", `{"kind":"webhook","spec":{"token":"owned"}}`))
	paused := decode[workflows.WorkflowTrigger](t, req(t, f, "PATCH", "/workflow-triggers/"+tr.ID, `{"enabled":false}`, "X-User", "other"))
	var author string
	if e = f.db.Reader.QueryRowContext(ctx, "SELECT updated_by FROM workflow_triggers WHERE id=?", paused.ID).Scan(&author); e != nil || author != f.owner.ID {
		t.Fatal(author, e)
	}
	edited := decode[workflows.WorkflowTrigger](t, req(t, f, "PATCH", "/workflow-triggers/"+tr.ID, `{"spec":{"token":"edited"}}`, "X-User", "other"))
	if e = f.db.Reader.QueryRowContext(ctx, "SELECT updated_by FROM workflow_triggers WHERE id=?", edited.ID).Scan(&author); e != nil || author != f.other.ID {
		t.Fatal(author, e)
	}
}

func TestSourceScratchEmpty404AndVersionPathExtraction(t *testing.T) {
	f := setup(t)
	w := req(t, f, "GET", "/workspaces/scr%61tch/workflows", "")
	if w.Code != 404 || w.Body.Len() != 0 {
		t.Error(w.Code, w.Body.String())
	}
	wf := create(t, f)
	w = req(t, f, "GET", "/workflows/"+wf.ID+"/versions/nope", "")
	if w.Code != 400 || w.Body.String() != "Invalid URL: Cannot parse value at index 1 with value `nope` to a `i64`" {
		t.Error(w.Code, w.Body.String())
	}
	w = req(t, f, "GET", "/workflows/%ff", "")
	if w.Code != 400 || w.Body.String() != "Invalid UTF-8 in `id`" {
		t.Error(w.Code, w.Body.String())
	}
	_ = decode[workflows.Workflow](t, req(t, f, "POST", "/workflows/"+wf.ID+"/versions/0001/restore", `{}`))
	versions := decode[[]workflows.WorkflowVersion](t, req(t, f, "GET", "/workflows/"+wf.ID+"/versions", ""))
	if versions[0].Note != "restored from v1" {
		t.Error(versions[0].Note)
	}
}

func TestHEADExtractorErrorsRetainLengthWithoutBody(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	w := req(t, f, "HEAD", "/workflows/"+wf.ID+"/versions/nope", "")
	if w.Code != 400 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
}

func TestLiveHumanGateRequiresActualHumanHTTPDecision(t *testing.T) {
	f := setup(t)
	wf := decode[workflows.Workflow](t, req(t, f, "POST", "/workspaces/"+f.ws+"/workflows", `{"name":"Live gate","graph":{"nodes":[{"id":"gate","kind":"human_approval","params":{"prompt":"Review me"}},{"id":"after","kind":"log"}],"edges":[{"id":"next","source":"gate","target":"after"}]}}`))
	r := decode[workflows.WorkflowRun](t, req(t, f, "POST", "/workflows/"+wf.ID+"/run", `{}`))
	end := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(end) {
		v, e := f.store.GetRun(context.Background(), r.ID)
		if e != nil {
			t.Fatal(e)
		}
		if v.WaitingApproval {
			ready = true
			break
		}
		if v.Status == workflows.RunError {
			t.Fatal(v)
		}
		time.Sleep(time.Millisecond)
	}
	if !ready {
		t.Fatal("actual gate did not park")
	}
	w := req(t, f, "POST", "/workflow-runs/"+r.ID+"/approve", `{"node_id":"gate","approved":true}`, "X-Agent", "managed")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	parked, e := f.store.GetRun(context.Background(), r.ID)
	if e != nil || !parked.WaitingApproval {
		t.Fatal("agent request changed the waiting human gate", parked, e)
	}
	_ = decode[map[string]any](t, req(t, f, "POST", "/workflow-runs/"+r.ID+"/approve", `{"node_id":"gate","approved":true,"note":"human reviewed"}`))
	got := settled(t, f, r.ID)
	if got.Status != workflows.RunSuccess || got.WaitingApproval || !strings.Contains(string(got.Nodes[0].Output), `"prompt":"Review me"`) {
		t.Fatal(got)
	}
}
