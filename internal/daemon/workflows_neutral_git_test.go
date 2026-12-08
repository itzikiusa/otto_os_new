package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workflowhttp"
	"otto/internal/workflows"
	"strings"
	"testing"
	"time"
)

func TestComposeWorkflowsNeutralGitRefusesGitRunsAndPreservesPersistedBranchSettings(t *testing.T) {
	f := newUsageHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: f.opts.Home, DataDir: t.TempDir(), IngestBase: f.opts.APIOrigin, Isolated: true})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	u := f.compose(t)

	r, err := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, providers, f.bus, u, workflowHostOptions{
		Home:       f.opts.Home,
		APIOrigin:  f.opts.APIOrigin,
		NeutralGit: true,
	})
	if err != nil {
		t.Fatalf("neutral-git composeWorkflows failed: %v", err)
	}
	t.Cleanup(r.Close)
	h := dispatchWorkflows(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)

	// 1) Non-Git workflow still runs cleanly in neutral Git mode.
	pureBody := `{"name":"pure","graph":{"nodes":[{"id":"start","kind":"manual_trigger"},{"id":"log","kind":"log"}],"edges":[{"id":"e1","source":"start","target":"log"}]}}`
	w := usageHostRequest(h, "POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/workflows", pureBody, f.token)
	if w.Code != 200 {
		t.Fatalf("create pure workflow failed: %d %s", w.Code, w.Body.String())
	}
	var pureWf workflows.Workflow
	if err := json.Unmarshal(w.Body.Bytes(), &pureWf); err != nil {
		t.Fatal(err)
	}
	w = usageHostRequest(h, "POST", "/api/v1/workflows/"+pureWf.ID+"/run", `{"input":{}}`, f.token)
	if w.Code != 200 {
		t.Fatalf("run pure workflow failed: %d %s", w.Code, w.Body.String())
	}

	// 2) Persist a Git workflow with saved branch configuration.
	gitBody := `{"name":"release-pr","graph":{"nodes":[{"id":"pr","kind":"git_pr","params":{"base":"release/2026.12","branch":"feat/keep-saved-branch","draft":true}}],"edges":[]}}`
	w = usageHostRequest(h, "POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/workflows", gitBody, f.token)
	if w.Code != 200 {
		t.Fatalf("create git workflow failed in neutral mode: %d %s", w.Code, w.Body.String())
	}
	var gitWf workflows.Workflow
	if err := json.Unmarshal(w.Body.Bytes(), &gitWf); err != nil {
		t.Fatal(err)
	}

	// 3) Starting a Git-scoped run with repos[] fails closed at HTTP admission with typed neutral refusal.
	w = usageHostRequest(h, "POST", "/api/v1/workflows/"+gitWf.ID+"/run", `{"input":{"repos":[{"repo":"repo-alpha","name":"feat/keep-saved-branch","kind":"branch","base":"release/2026.12"}]}}`, f.token)
	if w.Code != 400 || !strings.Contains(w.Body.String(), workflowhttp.ErrGitCapabilityUnavailable.Error()) {
		t.Fatalf("expected 400 neutral refusal for repos[], got %d %s", w.Code, w.Body.String())
	}

	// 4) Starting git_pr without repos[] fails closed in workflow service without mutating saved workflow.
	w = usageHostRequest(h, "POST", "/api/v1/workflows/"+gitWf.ID+"/run", `{"input":{}}`, f.token)
	if w.Code != 200 {
		t.Fatalf("expected run admission for empty input before node refusal, got %d %s", w.Code, w.Body.String())
	}
	var run workflows.WorkflowRun
	if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, err := r.store.GetRun(f.ctx, run.ID)
		if err == nil && got.Status == workflows.RunError {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	got, err := r.store.GetRun(f.ctx, run.ID)
	if err != nil || got.Status != workflows.RunError {
		t.Fatalf("expected git_pr run to fail closed in neutral mode, got status=%s err=%v", got.Status, err)
	}

	// 5) Re-read persisted workflow: saved branch configuration must remain untouched.
	w = usageHostRequest(h, "GET", "/api/v1/workflows/"+gitWf.ID, "", f.token)
	if w.Code != 200 {
		t.Fatalf("GET git workflow failed: %d %s", w.Code, w.Body.String())
	}
	var saved workflows.Workflow
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := json.Unmarshal(saved.Graph.Nodes[0].Params, &params); err != nil {
		t.Fatal(err)
	}
	if saved.Version != gitWf.Version || params["base"] != "release/2026.12" || params["branch"] != "feat/keep-saved-branch" || params["draft"] != true {
		t.Fatalf("persisted branch settings mutated on neutral refusal: version=%d params=%+v", saved.Version, params)
	}
}
