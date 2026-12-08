package workflows

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestGitPRRequiresActualHostWithoutSideEffects(t *testing.T) {
	s, store, _, _ := workflowService(t)
	wf, e := store.Create(context.Background(), "w", "Git unavailable", "", "", Graph{Nodes: []Node{{ID: "pr", Kind: "git_pr", Params: json.RawMessage(`{}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "actual Git workflow host unavailable") {
		t.Fatal(got)
	}
	o := s.o
	o.Git = &WorkflowGitHost{}
	if child, e := NewService(o); e == nil {
		child.Close()
		t.Fatal("incomplete Git workflow host accepted")
	}
}
