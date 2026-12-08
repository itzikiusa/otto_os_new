//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Uses only the actual application handler and existing isolated host factories.
// integrated captures private HOME + reserved origin, private unavailable Usage
// engine/native adapters, actual selected Store/auth/bus/manager. No second
// workflow runtime, fixture executor, process HOME mutation or Git CLI is used.
func TestIntegratedWorkflowsMountedRoutesAndAuthority(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "mounted-workflow-root", true)
	for _, tc := range []struct {
		name, method, path, token string
		code                      int
	}{
		{"GET_node_types_root", "GET", "/api/v1/workflows/node-types", token, 200},
		{"GET_node_types_anonymous", "GET", "/api/v1/workflows/node-types", "", 401},
		{"POST_node_types_root", "POST", "/api/v1/workflows/node-types", token, 405},
		{"GET_templates_root", "GET", "/api/v1/workflows/templates", token, 200},
		{"GET_unknown_run_child_root", "GET", "/api/v1/workflow-runs/missing/unknown", token, 404},
		{"POST_generate_missing_content_type_root", "POST", "/api/v1/workspaces/missing/workflows/generate", token, 415},
		{"POST_generate_anonymous", "POST", "/api/v1/workspaces/missing/workflows/generate", "", 401},
		{"PUT_generate_root", "PUT", "/api/v1/workspaces/missing/workflows/generate", token, 405},
		{"POST_unknown_generate_child_root", "POST", "/api/v1/workspaces/missing/workflows/generate/unknown", token, 404},
	} {
		t.Run(tc.name, func(t *testing.T) { status(t, call(t, f.app.handler, tc.method, tc.path, "", tc.token, nil), tc.code) })
	}
	// Source Json<GenerateReq> extraction precedes workspace lookup/generation.
	generatePath := "/api/v1/workspaces/missing/workflows/generate"
	status(t, call(t, f.app.handler, "POST", generatePath, `{`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", generatePath, `{}`, token, nil), 422)
	status(t, call(t, f.app.handler, "POST", generatePath, `{"description":"private fixture"}`, token, nil), 404)

	user, ordinary := seedAccount(t, f, "mounted-workflow-no-grant", false)
	if e := access.NewGrantsRepo(f.store).SetGrants(context.Background(), user.ID, []access.Grant{}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/workflows/node-types", "", ordinary, nil), 200)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workflows/templates", "", ordinary, nil), 403)
	status(t, call(t, f.app.handler, "POST", generatePath, `{`, ordinary, nil), 403)
}

func TestIntegratedWorkflowsMountedEightKindsAndHumanApproval(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "mounted-workflow-eight", true)
	ctx := context.Background()
	ws, e := workspaces.New(f.store).Create(ctx, "Mounted workflow", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	// Registered path from another workspace is source-authorized without an extra
	// GitView check and short-circuits Git preflight. Only private paths are used.
	other, e := workspaces.New(f.store).Create(ctx, "Other registered", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	home, ok := f.options.Home()
	if !ok {
		t.Fatal("private fixture home absent")
	}
	registered := filepath.Join(home, "registered")
	if _, e = gitservice.NewStore(f.store).CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: other.ID, Name: "registered", Path: registered}); e != nil {
		t.Fatal(e)
	}
	body := `{"name":"Mounted eight","graph":{"nodes":[{"id":"start","kind":"manual_trigger"},{"id":"patch","kind":"transform","params":{"json":{"value":7}}},{"id":"condition","kind":"condition","params":{"expr":"true"}},{"id":"loop","kind":"loop","params":{"max_iterations":1,"steps":[{"kind":"log"}]}},{"id":"delay","kind":"delay","params":{"ms":10}},{"id":"budget","kind":"budget_gate","params":{"provider":"claude"}},{"id":"gate","kind":"human_approval"},{"id":"end","kind":"log"}],"edges":[{"id":"a","source":"start","target":"patch"},{"id":"b","source":"patch","target":"condition"},{"id":"c","source":"condition","target":"loop"},{"id":"d","source":"loop","target":"delay"},{"id":"e","source":"delay","target":"budget"},{"id":"f","source":"budget","target":"gate"},{"id":"g","source":"gate","target":"end"}]}}`
	wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/workflows", body, token, nil))
	input, _ := json.Marshal(map[string]any{"input": map[string]string{"working_directory": filepath.Join(registered, "new-child")}})
	run := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+wf.ID+"/run", string(input), token, nil))
	mountedWorkflowWait(t, f, run.ID, func(r workflows.WorkflowRun) bool { return r.WaitingApproval })
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: owner.ID, Kind: sessionmodel.Agent, Provider: "claude", CWD: ws.RootPath, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.store).IssueSessionAPIToken(ctx, owner.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workflow-runs/" + run.ID + "/approve"
	status(t, call(t, f.app.handler, "POST", path, `{"node_id":"gate","approved":true}`, managed, nil), 403)
	status(t, call(t, f.app.handler, "POST", path, `{"node_id":"gate","approved":true,"note":"actual human"}`, token, nil), 200)
	got := mountedWorkflowWait(t, f, run.ID, func(r workflows.WorkflowRun) bool { return r.Status == workflows.RunSuccess })
	if got.WaitingApproval || len(got.Nodes) != 8 {
		t.Fatal(got)
	}
	for _, node := range got.Nodes {
		if node.Status != workflows.NodeSuccess {
			t.Fatal("eight-kind node not executed", node)
		}
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/workflow-runs/"+run.ID, "", token, nil), 200)
	// The actual Swarm repository must report a missing project as failure.
	missingProject := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/workflows", `{"name":"Missing project","graph":{"nodes":[{"id":"external","kind":"swarm_task","params":{"swarm_id":"missing-private-fixture","project_id":"unused"}}],"edges":[]}}`, token, nil))
	bad := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+missingProject.ID+"/run", `{}`, token, nil))
	failed := mountedWorkflowWait(t, f, bad.ID, func(r workflows.WorkflowRun) bool { return r.Status == workflows.RunError })
	if failed.Error == nil || *failed.Error != "one or more nodes failed" || len(failed.Nodes) != 1 || failed.Nodes[0].Status != workflows.NodeError || failed.Nodes[0].Error == nil || !strings.Contains(*failed.Nodes[0].Error, "swarm_task: project: not found") {
		t.Fatal(failed)
	}
}

func TestIntegratedWorkflowsMountedCloseJoinsBodyAndParkedDriver(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "mounted-workflow-close", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Close workflow", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/workflows", `{"name":"Park","graph":{"nodes":[{"id":"gate","kind":"human_approval"}],"edges":[]}}`, token, nil))
	run := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+wf.ID+"/run", `{}`, token, nil))
	mountedWorkflowWait(t, f, run.ID, func(r workflows.WorkflowRun) bool { return r.WaitingApproval })
	body := newUsageStalledBody()
	defer body.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/"+ws.ID+"/workflows", nil)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("mounted extraction not entered")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		body.Close()
		<-closed
		t.Fatal("application failed to join workflow extraction/driver")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("application Close returned before workflow request joined")
	}
	if e = f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed state closed", e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/workflows/node-types", "", token, nil), 503)
}
