package daemon

import (
	"context"
	"net/http"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workflowhttp"
	"otto/internal/workflows"
	"testing"
)

type workflowVersionRaceLocator struct {
	workflowhttp.RepoLocator
	beforeAdmission func()
}

func (l *workflowVersionRaceLocator) ListAllRepos(ctx context.Context) ([]workflowhttp.RepoRef, error) {
	if edit := l.beforeAdmission; edit != nil {
		l.beforeAdmission = nil
		edit()
	}
	return l.RepoLocator.ListAllRepos(ctx)
}

func TestMountedWorkflowRunRefusesVersionChangedAfterValidation(t *testing.T) {
	f := newUsageHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{
		LookupEnv:      func(string) (string, bool) { return "", false },
		ResolvesOnPath: func(string) bool { return false },
	})
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers,
		sessionmanager.Options{Home: f.opts.Home, DataDir: t.TempDir(), IngestBase: f.opts.APIOrigin, Isolated: true})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	locator := &workflowVersionRaceLocator{RepoLocator: workflowhttp.NewNeutralRepoLocator()}
	usage := f.compose(t)
	runtime, err := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, providers, f.bus, usage,
		workflowHostOptions{Home: f.opts.Home, APIOrigin: f.opts.APIOrigin, RepoLocator: locator})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.Close)
	h := dispatchWorkflows(http.NotFoundHandler(), runtime)
	base := "/api/v1/workspaces/" + f.session.WorkspaceID + "/workflows"
	wf := mountedWorkflowDecode[workflows.Workflow](t, usageHostRequest(h, "POST", base,
		`{"name":"Run revision fixture","graph":{"nodes":[{"id":"start","kind":"manual_trigger"},{"id":"log","kind":"log"}],"edges":[{"id":"a","source":"start","target":"log"}]}}`, f.token))
	if wf.Version != 1 {
		t.Fatalf("initial workflow revision = %d, want 1", wf.Version)
	}
	path := "/api/v1/workflows/" + wf.ID

	// Location validation starts after graph validation and before admission.
	// Commit a real edit through the same mount while the Run request is there.
	locator.beforeAdmission = func() {
		edited := mountedWorkflowDecode[workflows.Workflow](t, usageHostRequest(h, "PATCH", path,
			`{"instructions":"committed after Run read the definition"}`, f.token))
		if edited.ID != wf.ID || edited.Version != 2 {
			t.Fatalf("writer did not commit v2: %+v", edited)
		}
	}
	assertConflict := func(body string) {
		t.Helper()
		res := usageHostRequest(h, "POST", path+"/run", body, f.token)
		status(t, res, http.StatusConflict)
		problem := jsonBody(t, res)
		if problem["code"] != "conflict" ||
			problem["message"] != "conflict: The workflow changed. Reload and review it before running." {
			t.Fatalf("unexpected conflict body: %+v", problem)
		}
		runs, err := runtime.store.ListRuns(f.ctx, wf.ID)
		if err != nil || len(runs) != 0 {
			t.Fatalf("rejected Run left saved rows: %v %v", runs, err)
		}
	}
	assertConflict(`{"input":{}}`)
	if locator.beforeAdmission != nil {
		t.Fatal("the writer did not run after validation")
	}
	assertConflict(`{"input":{},"expected_version":1}`)

	run := mountedWorkflowDecode[workflows.WorkflowRun](t, usageHostRequest(h, "POST", path+"/run",
		`{"input":{},"expected_version":2}`, f.token))
	if run.WorkflowID != wf.ID || run.WorkspaceID != wf.WorkspaceID || run.Status != workflows.RunPending ||
		run.WorkflowVersion == nil || *run.WorkflowVersion != 2 || run.CreatedBy == nil || *run.CreatedBy != f.owner.ID {
		t.Fatalf("current-version retry did not admit the selected version and actor: %+v", run)
	}
	runs, err := runtime.store.ListRuns(f.ctx, wf.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("expected only the admitted retry: %v %v", runs, err)
	}
}
