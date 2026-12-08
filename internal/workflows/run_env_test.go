package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/workspaces"
	"testing"
)

func TestRunDerivedInputPreservesUnsetFallbackAndAdmissionSnapshot(t *testing.T) {
	s, _, _, _ := workflowService(t)
	r := WorkflowRun{ID: "private", Input: json.RawMessage(`{"base":"original"}`)}
	wf := Workflow{}
	s.mu.Lock()
	s.budgets[r.ID] = &activeBudget{provider: "captured-provider", providerResolved: true}
	s.mu.Unlock()
	if got := s.runInput(r.ID, wf, r); string(got) != string(r.Input) {
		t.Fatal("unset derived input replaced request", string(got))
	}
	derived := json.RawMessage(`{"working_directory":"/isolated"}`)
	s.setRunInput(r.ID, derived)
	derived[2] = 'X'
	got := s.runInput(r.ID, wf, r)
	if string(got) != `{"working_directory":"/isolated"}` {
		t.Fatal(string(got))
	}
	got[2] = 'Y'
	if got := s.runInput(r.ID, wf, r); string(got) != `{"working_directory":"/isolated"}` {
		t.Fatal(string(got))
	}
	if provider := s.nodeDefaultProvider(context.Background(), r.ID, workspaces.Workspace{}); provider != "captured-provider" {
		t.Fatal(provider)
	}
	s.mu.Lock()
	delete(s.budgets, r.ID)
	s.mu.Unlock()
}
