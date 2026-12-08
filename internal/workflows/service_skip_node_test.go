package workflows

import (
	"context"
	"encoding/json"
	"testing"
)

func TestWorkflowCapturedSkipNeverTargetsTheNextStep(t *testing.T) {
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "captured skip", "", "", Graph{Nodes: []Node{{ID: "first", Kind: "log"}, {ID: "second", Kind: "log"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := store.CreateRun(ctx, wf.ID, "w", json.RawMessage(`{}`), nil)
	if e != nil {
		t.Fatal(e)
	}
	nodes := []NodeRunState{{NodeID: "first", Status: NodeRunning}, {NodeID: "second", Status: NodePending}}
	if _, e = store.UpdateRun(ctx, run.ID, RunRunning, nodes, nil, false); e != nil {
		t.Fatal(e)
	}
	if ok, e := s.RequestSkipNode(ctx, run.ID, "second"); e != nil || ok {
		t.Fatal("future step accepted", ok, e)
	}
	if ok, e := s.RequestSkipNode(ctx, run.ID, "first"); e != nil || !ok {
		t.Fatal(ok, e)
	}
	if s.consumeSkip(run.ID, "second") || !s.consumeSkip(run.ID, "first") {
		t.Fatal("captured node marker changed target")
	}
	nodes[0].Status = NodeSuccess
	nodes[1].Status = NodeRunning
	if _, e = store.UpdateRun(ctx, run.ID, RunRunning, nodes, nil, false); e != nil {
		t.Fatal(e)
	}
	if ok, e := s.RequestSkipNode(ctx, run.ID, "first"); e != nil || ok {
		t.Fatal("stale control skipped next step", ok, e)
	}
	if s.consumeSkip(run.ID, "second") {
		t.Fatal("stale marker reached next step")
	}
	s.Close()
	if _, e = s.RequestSkipNode(ctx, run.ID, "second"); e == nil {
		t.Fatal("closed service admitted captured skip")
	}
}
