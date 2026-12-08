package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestNeutralGitEditionRefusalPreservesSavedWorkflowBranchConfig(t *testing.T) {
	s, store, _, _ := workflowService(t)
	ctx := context.Background()

	const wantParams = `{"base":"release/2026.12","branch":"feat/keep-saved-branch","draft":true}`
	wf, err := store.Create(
		ctx,
		"w",
		"Release branch PR",
		"Verify neutral edition refuses Git without mutating saved workflow branch config",
		"",
		Graph{Nodes: []Node{{ID: "pr", Kind: "git_pr", Params: json.RawMessage(wantParams)}}},
		"u",
	)
	if err != nil {
		t.Fatal(err)
	}

	runDeclared, err := s.Start(ctx, StartRequest{
		WorkflowID:  wf.ID,
		WorkspaceID: "w",
		Input:       json.RawMessage(`{"repos":[{"repo":"repo-alpha","name":"feat/keep-saved-branch","kind":"branch","base":"release/2026.12"}]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	gotDeclared := awaitWorkflow(t, store, runDeclared.ID)
	if gotDeclared.Status != RunError || gotDeclared.Error == nil || !IsNeutralGitRefusal(errors.New(*gotDeclared.Error)) {
		t.Fatalf("expected neutral edition repos refusal, got status=%s err=%v", gotDeclared.Status, gotDeclared.Error)
	}

	runNode, err := s.Start(ctx, StartRequest{
		WorkflowID:  wf.ID,
		WorkspaceID: "w",
		Input:       json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	gotNode := awaitWorkflow(t, store, runNode.ID)
	if gotNode.Status != RunError || len(gotNode.Nodes) != 1 || gotNode.Nodes[0].Error == nil || !IsNeutralGitRefusal(errors.New(*gotNode.Nodes[0].Error)) {
		t.Fatalf("expected neutral edition git_pr refusal, got status=%s nodes=%+v", gotNode.Status, gotNode.Nodes)
	}

	saved, err := store.Get(ctx, wf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Version != wf.Version || len(saved.Graph.Nodes) != 1 {
		t.Fatalf("saved workflow mutated on neutral refusal: %+v", saved)
	}
	var gotParams map[string]any
	if err := json.Unmarshal(saved.Graph.Nodes[0].Params, &gotParams); err != nil {
		t.Fatal(err)
	}
	if gotParams["base"] != "release/2026.12" || gotParams["branch"] != "feat/keep-saved-branch" || gotParams["draft"] != true {
		t.Fatalf("saved branch config corrupted after neutral refusal: %+v", gotParams)
	}
}
