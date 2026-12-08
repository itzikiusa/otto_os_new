package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/usage/budget"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

func workflowHostFixture(t *testing.T) (*usageHostFixture, *workflowRuntime) {
	t.Helper()
	f := newUsageHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: f.opts.Home, DataDir: t.TempDir(), IngestBase: f.opts.APIOrigin, Isolated: true})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	u := f.compose(t)
	r, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, providers, f.bus, u, workflowHostOptions{Home: f.opts.Home, APIOrigin: f.opts.APIOrigin, Git: newTestDaemonGitStore(f.store)})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	return f, r
}
func TestWorkflowHostActualHTTPBorrowedAuthorityAndClose(t *testing.T) {
	f, r := workflowHostFixture(t)
	h := dispatchWorkflows(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	w := usageHostRequest(h, "GET", "/api/v1/workflows/node-types", "", f.token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := usageHostRequest(h, "GET", "/api/v1/workflows/node-types", "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	for _, path := range []string{"/api/v1/workspaces/" + f.session.WorkspaceID + "/workflows/generate/unknown", "/api/v1/not-workflows"} {
		if w := usageHostRequest(h, "POST", path, `{}`, f.token); w.Code != 418 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	body := `{"name":"real","graph":{"nodes":[{"id":"start","kind":"manual_trigger"},{"id":"delay","kind":"delay","params":{"ms":20}},{"id":"log","kind":"log"}],"edges":[{"id":"a","source":"start","target":"delay"},{"id":"b","source":"delay","target":"log"}]}}`
	path := "/api/v1/workspaces/" + f.session.WorkspaceID + "/workflows"
	w = usageHostRequest(h, "POST", path, body, f.token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var wf workflows.Workflow
	if e := json.Unmarshal(w.Body.Bytes(), &wf); e != nil {
		t.Fatal(e)
	}
	w = usageHostRequest(h, "POST", "/api/v1/workflows/"+wf.ID+"/run", `{"input":{"real":true}}`, f.token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var run workflows.WorkflowRun
	if e := json.Unmarshal(w.Body.Bytes(), &run); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		v, e := r.store.GetRun(f.ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if v.Status == workflows.RunSuccess {
			break
		}
		if v.Status == workflows.RunError || time.Now().After(deadline) {
			t.Fatal(v)
		}
		time.Sleep(time.Millisecond)
	}
	r.Close()
	r.Close()
	if w := usageHostRequest(h, "GET", "/api/v1/workflows/node-types", "", f.token); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := f.store.Reader.PingContext(f.ctx); e != nil {
		t.Fatal(e)
	}
	if _, e := f.manager.Get(f.ctx, f.session.ID); e != nil {
		t.Fatal(e)
	}
	if w := usageHostRequest(dispatchUsage(http.NotFoundHandler(), r.usage), "GET", "/api/v1/usage/status", "", f.token); w.Code != 200 {
		t.Fatal("borrowed usage closed", w.Code)
	}
}
func TestWorkflowHostDoesNotRecoverCopiedRows(t *testing.T) {
	f := newUsageHostFixture(t)
	store := workflows.NewStore(f.store)
	ws, e := workspaces.New(f.store).Get(f.ctx, f.session.WorkspaceID)
	if e != nil {
		t.Fatal(e)
	}
	wf, e := store.Create(f.ctx, ws.ID, "copied", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "manual", Kind: "manual_trigger"}}}, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	run, e := store.CreateRun(f.ctx, wf.ID, ws.ID, json.RawMessage(`{}`), nil)
	if e != nil {
		t.Fatal(e)
	}
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: f.opts.Home, DataDir: t.TempDir(), IngestBase: f.opts.APIOrigin, Isolated: true})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	u := f.compose(t)
	r, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, providers, f.bus, u, workflowHostOptions{Home: f.opts.Home, APIOrigin: f.opts.APIOrigin, Git: newTestDaemonGitStore(f.store)})
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	time.Sleep(30 * time.Millisecond)
	row, e := r.store.GetRun(f.ctx, run.ID)
	if e != nil || row.Status != workflows.RunPending {
		t.Fatal("durable row auto-admitted", row, e)
	}
}
func TestWorkflowHostRejectsAbsentDependencies(t *testing.T) {
	f, r := workflowHostFixture(t)
	if _, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, nil, f.bus, r.usage, workflowHostOptions{Home: f.opts.Home, APIOrigin: f.opts.APIOrigin, Git: newTestDaemonGitStore(f.store)}); e == nil {
		t.Fatal("nil provider registry accepted")
	}
	if _, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, meta.NewRegistry(nil, meta.Host{}), f.bus, nil, workflowHostOptions{}); e == nil {
		t.Fatal("missing actual usage accepted")
	}
	// Dispatch must not consume an unsupported route even with an authenticated bearer.
	q := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/workflows/generate/unknown", strings.NewReader(`{}`))
	if r.handler.Handles(q) {
		t.Fatal("unsupported generator child registered")
	}
}

func TestWorkflowHostActualBudgetAndHumanGate(t *testing.T) {
	f, r := workflowHostFixture(t)
	ctx := f.ctx
	cfg := budget.Config{Enforce: true, BlockOnExceed: true, Workspaces: []budget.WorkspaceBudget{{WorkspaceID: f.session.WorkspaceID, MonthlyUSD: 10}}}
	if e := r.usage.budgets.SaveConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	verdict := r.usage.budgets.CheckBudget(ctx, f.session.WorkspaceID, "claude")
	if !verdict.Blocked || verdict.Reason == nil || !strings.Contains(*verdict.Reason, "unavailable") {
		t.Fatal("actual unstarted engine did not fail closed", verdict)
	}
	cfg.BlockOnExceed = false
	if e := r.usage.budgets.SaveConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	graph := workflows.Graph{Nodes: []workflows.Node{{ID: "budget", Kind: "budget_gate", Params: json.RawMessage(`{"provider":"claude"}`)}, {ID: "gate", Kind: "human_approval"}}, Edges: []workflows.Edge{{ID: "a", Source: "budget", Target: "gate"}}}
	wf, e := r.store.Create(ctx, f.session.WorkspaceID, "actual", "", "", graph, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	run, e := r.service.Start(ctx, workflows.StartRequest{WorkflowID: wf.ID, WorkspaceID: wf.WorkspaceID, Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	end := time.Now().Add(3 * time.Second)
	for {
		row, e := r.store.GetRun(ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if row.WaitingApproval {
			break
		}
		if row.Status == workflows.RunError || time.Now().After(end) {
			t.Fatal(row)
		}
		time.Sleep(time.Millisecond)
	}
	managed, _, e := f.tokens.IssueSessionAPIToken(ctx, f.owner.ID, f.session.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workflow-runs/" + run.ID + "/approve"
	if w := usageHostRequest(r, "POST", path, `{"node_id":"gate","approved":true}`, managed); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := usageHostRequest(r, "POST", path, `{"node_id":"gate","approved":true}`, f.token); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for {
		row, e := r.store.GetRun(ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if row.Status == workflows.RunSuccess {
			break
		}
		if row.Status == workflows.RunError || time.Now().After(end) {
			t.Fatal(row)
		}
		time.Sleep(time.Millisecond)
	}
}
func TestWorkflowHostCloseInterruptsAcceptedBodyAndParkedDriver(t *testing.T) {
	f, r := workflowHostFixture(t)
	wf, e := r.store.Create(f.ctx, f.session.WorkspaceID, "park", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "gate", Kind: "human_approval"}}}, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	run, e := r.service.Start(f.ctx, workflows.StartRequest{WorkflowID: wf.ID, WorkspaceID: wf.WorkspaceID, Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	end := time.Now().Add(3 * time.Second)
	for {
		v, e := r.store.GetRun(f.ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if v.WaitingApproval {
			break
		}
		if time.Now().After(end) {
			t.Fatal(v)
		}
		time.Sleep(time.Millisecond)
	}
	body := newUsageStalledBody()
	defer body.Close()
	req := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/workflows", nil)
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.token)
	handled := make(chan struct{})
	go func() { defer close(handled); r.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no accepted extraction")
	}
	closed := make(chan struct{})
	go func() { r.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		body.Close()
		t.Fatal("Close failed to join accepted body/parked driver")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("request not joined")
	}
	counts := r.service.RuntimeCounts()
	if counts.Active != 0 || counts.Parked != 0 || counts.Drivers != 0 || counts.Queued != 0 {
		t.Fatal(counts)
	}
	if e := f.store.Reader.PingContext(f.ctx); e != nil {
		t.Fatal(e)
	}
}
