//go:build (darwin || linux) && cgo

package workflows

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func awaitManagedWorkflow(t *testing.T, store *Store, id string, wait time.Duration) WorkflowRun {
	t.Helper()
	deadline := time.Now().Add(wait)
	for {
		r, e := store.GetRun(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		if r.Status == RunSuccess || r.Status == RunError || r.Status == RunCanceled {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatal("actual managed turn failed to settle", r)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWorkflowManagedAgentLoopKeepsIterationDuplicatePaths(t *testing.T) {
	s, store, m, home := managedWorkflowFixture(t, "fixture")
	ctx := context.Background()
	params := json.RawMessage(`{"max_iterations":1,"until":"true","steps":[{"kind":"agent_prompt","name":"Same","params":{"provider":"fixture","prompt":"First private step"}},{"kind":"agent_prompt","name":"Same","params":{"provider":"fixture","prompt":"Second private step"}}]}`)
	wf, e := store.Create(ctx, "w", "Private loop", "", "", Graph{Nodes: []Node{{ID: "loop", Kind: "loop", Params: params}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitManagedWorkflow(t, store, r.ID, 25*time.Second)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || len(got.Nodes[0].Sessions) != 2 {
		t.Fatal(got)
	}
	paths := map[string]bool{}
	for _, sid := range got.Nodes[0].Sessions {
		row, e := m.Get(ctx, sid)
		if e != nil || row.ProviderSessionID == nil {
			t.Fatal(row, e)
		}
		packet, e := os.ReadFile(filepath.Join(home, "observed-"+*row.ProviderSessionID+".json"))
		if e != nil {
			t.Fatal(e)
		}
		var values struct {
			Done   string `json:"done"`
			Prompt string `json:"prompt"`
		}
		if e := json.Unmarshal(packet, &values); e != nil {
			t.Fatal(e)
		}
		paths[filepath.Base(values.Done)] = true
		if !strings.Contains(values.Prompt, "[your handoff — required]") {
			t.Fatal(values.Prompt)
		}
	}
	iteration := uint64(1)
	for k := 0; k < 2; k++ {
		if want := StepBaseName(1, "Same", &iteration, &k) + ".md"; !paths[want] {
			t.Fatal("typed duplicate loop scope lost", want, paths)
		}
	}
	for _, id := range []string{"loop#1.0", "loop#1.1"} {
		cp, e := store.Checkpoint(ctx, r.ID, id)
		if e != nil || cp == nil || cp.Status != NodeSuccess || !strings.Contains(string(cp.Output), "private process handoff") {
			t.Fatal(cp, e)
		}
	}
}

func TestWorkflowManagedAgentClaudeWaitsForActualDelegatedChild(t *testing.T) {
	s, store, _, _ := managedWorkflowFixture(t, "claude")
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Private Claude", "", "", Graph{Nodes: []Node{{ID: "agent", Kind: "agent_prompt", Params: json.RawMessage(`{"provider":"claude","prompt":"Wait for the private delegated task before completion"}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(12 * time.Second)
	for {
		got, e := store.GetRun(ctx, r.ID)
		if e != nil {
			t.Fatal(e)
		}
		if len(got.Nodes) > 0 && got.Nodes[0].Activity != nil && got.Nodes[0].Activity.PendingTasks == 1 {
			a := got.Nodes[0].Activity
			if got.Status != RunRunning || len(a.Subagents) != 1 || a.Subagents[0].Description != "private delegated task" || a.Subagents[0].Status != "running" {
				t.Fatal(got)
			}
			break
		}
		if got.Status == RunSuccess || got.Status == RunError || time.Now().After(deadline) {
			t.Fatal("missing actual pending-child activity before completion", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	got := awaitManagedWorkflow(t, store, r.ID, 40*time.Second)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || len(got.Nodes[0].Sessions) != 1 {
		t.Fatal(got)
	}
	lines := strings.Join(got.Nodes[0].Logs, "\n")
	// Source turn_oracle.rs rule5 returns HandoffWrittenWaiting before rule6
	// Subagents. PhaseFeed annotates a child description only on Subagents, so
	// an already-written handoff does not produce that annotation in this case.
	if !strings.Contains(lines, "⚠ handoff written but 1 tasks still pending — waiting (up to 15m)") || !strings.Contains(lines, "⏸ agent idle — confirming completion (20s)") || !strings.Contains(lines, "✓ step complete (handoff + idle turn)") {
		t.Fatal(lines)
	}
	if got.Nodes[0].Activity == nil || got.Nodes[0].Activity.PendingTasks != 0 {
		t.Fatal(got.Nodes[0])
	}
}
