//go:build (darwin || linux) && cgo

package workflows

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/issues"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowManagedPrepareContextUsesSameActualAgentPhase(t *testing.T) {
	s, store, m, home := managedWorkflowFixture(t, "fixture")
	s.Close()
	h := &WorkflowContextHost{Issues: issues.NewRepository(store.db), Clients: issues.NewClientPool(), Secrets: secrets.NewFileStore(t.TempDir())}
	t.Cleanup(h.Clients.CloseIdleConnections)
	o := s.o
	o.Context = h
	owned, e := NewService(o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(owned.Close)
	wf, e := store.Create(context.Background(), "w", "Private prepare phase", "", "", Graph{Nodes: []Node{{ID: "context", Kind: "prepare_context", Params: json.RawMessage(`{"provider":"fixture","prompt":"  Actual optional analysis  "}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := owned.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{"base":"base-from-input"}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, owned, r.ID)
	if got.Status != RunSuccess || len(got.Nodes[0].Sessions) != 1 || !strings.Contains(string(got.Nodes[0].Output), `"jira":{"found":false}`) || !strings.Contains(string(got.Nodes[0].Output), `"reply":"private process handoff"`) || !strings.Contains(string(got.Nodes[0].Output), `"base":"base-from-input"`) {
		t.Fatal(got)
	}
	row, e := m.Get(context.Background(), got.Nodes[0].Sessions[0])
	if e != nil || row.ProviderSessionID == nil {
		t.Fatal(row, e)
	}
	packet, e := os.ReadFile(filepath.Join(home, "observed-"+*row.ProviderSessionID+".json"))
	if e != nil {
		t.Fatal(e)
	}
	var observed struct {
		Prompt string `json:"prompt"`
	}
	if e := json.Unmarshal(packet, &observed); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(observed.Prompt, "Actual optional analysis\n\n[input data]") || strings.Contains(observed.Prompt, "  Actual optional analysis  ") {
		t.Fatal(observed.Prompt)
	}
	if !strings.Contains(strings.Join(got.Nodes[0].Logs, "\n"), "agent phase complete") {
		t.Fatal(got.Nodes[0].Logs)
	}
}
