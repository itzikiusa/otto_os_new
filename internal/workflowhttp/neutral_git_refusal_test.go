package workflowhttp

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/workflows"
	"strings"
	"testing"
)

func TestWorkflowHTTPNeutralGitRefusalPreservesPersistedBranchSettings(t *testing.T) {
	f := setup(t)
	f.o.RepoLocator = NewNeutralRepoLocator()
	h, err := New(f.o)
	if err != nil {
		t.Fatalf("neutral workflowhttp.New failed: %v", err)
	}
	defer h.Close()
	f.h = h

	// 1) Persisting a workflow with saved Git branch config succeeds in neutral mode.
	body := `{"name":"Release PR","graph":{"nodes":[{"id":"pr","kind":"git_pr","params":{"base":"release/2026.12","branch":"feat/keep-saved-branch","draft":true}}],"edges":[]}}`
	created := req(t, f, "POST", "/workspaces/"+f.ws+"/workflows", body)
	if created.Code != 200 {
		t.Fatalf("expected workflow create 200 in neutral mode, got %d %s", created.Code, created.Body.String())
	}
	var wf workflows.Workflow
	if err := json.Unmarshal(created.Body.Bytes(), &wf); err != nil {
		t.Fatal(err)
	}

	// 2) Starting a run with repo_id or repos[] fails closed with typed neutral refusal.
	for _, payload := range []string{
		`{"input":{"repo_id":"repo-alpha"}}`,
		`{"input":{"repos":[{"repo":"repo-alpha","name":"feat/keep-saved-branch","kind":"branch","base":"release/2026.12"}]}}`,
	} {
		runResp := req(t, f, "POST", "/workflows/"+wf.ID+"/run", payload)
		if runResp.Code != 400 || !strings.Contains(runResp.Body.String(), ErrGitCapabilityUnavailable.Error()) {
			t.Fatalf("expected 400 neutral refusal for %s, got %d %s", payload, runResp.Code, runResp.Body.String())
		}
	}

	// 3) CommonDir on NeutralRepoLocator unwraps to ErrGitCapabilityUnavailable.
	if _, err := f.o.RepoLocator.CommonDir(context.Background(), t.TempDir()); !errors.Is(err, ErrGitCapabilityUnavailable) {
		t.Fatalf("expected errors.Is(err, ErrGitCapabilityUnavailable), got %v", err)
	}

	// 4) Re-reading persisted workflow proves saved branch config and version remain untouched.
	fetched := req(t, f, "GET", "/workflows/"+wf.ID, "")
	if fetched.Code != 200 {
		t.Fatalf("GET workflow failed: %d %s", fetched.Code, fetched.Body.String())
	}
	var saved workflows.Workflow
	if err := json.Unmarshal(fetched.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Version != wf.Version || len(saved.Graph.Nodes) != 1 {
		t.Fatalf("persisted workflow mutated after neutral refusal: %+v", saved)
	}
	var params map[string]any
	if err := json.Unmarshal(saved.Graph.Nodes[0].Params, &params); err != nil {
		t.Fatal(err)
	}
	if params["base"] != "release/2026.12" || params["branch"] != "feat/keep-saved-branch" || params["draft"] != true {
		t.Fatalf("saved branch config corrupted: %+v", params)
	}
}
