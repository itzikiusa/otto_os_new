//go:build (darwin || linux) && cgo

package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

func TestWorkflowManagedNoHandoffUsesSharedOwnedRunner(t *testing.T) {
	s, store, m, _ := managedWorkflowFixture(t, "claude")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	node := Node{ID: "draft", Kind: "git_pr", Name: "Draft", Params: json.RawMessage(`{"provider":"claude"}`)}
	wf, e := store.Create(ctx, "w", "Private transcript draft", "", "", Graph{Nodes: []Node{node}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := store.CreateRun(ctx, wf.ID, "w", json.RawMessage(`{}`), strPtr("u"))
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(store.db).Get(ctx, "w")
	if e != nil {
		t.Fatal(e)
	}
	spec := BuildNodeAgentTurn(NodeAgentTurnInput{WorkflowName: wf.Name, RunID: r.ID, Node: node, Provider: "claude", Prompt: "WORKFLOW_FIXTURE_NO_HANDOFF: produce actual transcript reply", CWD: ws.RootPath, StuckAfter: time.Minute})
	result, logs, e := s.runNodeAgent(ctx, r, wf, ws, node, spec)
	if e != nil || result.Reply != "private no-handoff reply" || result.SessionID == "" {
		t.Fatal(result, logs, e)
	}
	defer s.stopAgentSession(context.Background(), result.SessionID, r.ID)
	if strings.Contains(strings.Join(logs, "\n"), "handoff file missing") {
		t.Fatal("source no-handoff call emitted missing-file warning", logs)
	}
	row, e := m.Get(ctx, result.SessionID)
	if e != nil || !strings.Contains(string(row.Meta), `"node_kind":"git_pr"`) {
		t.Fatal(row, e)
	}
}
