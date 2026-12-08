package workflows

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestWorkflowCanceledCurrentSkipMarkerIsReaped(t *testing.T) {
	s, store, _, _ := workflowService(t)
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "wait", Kind: "delay", Params: json.RawMessage(`{"ms":10000}`)}}})
	deadline := time.Now().Add(5 * time.Second)
	for {
		row, e := store.GetRun(context.Background(), run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if len(row.Nodes) == 1 && row.Nodes[0].Status == NodeRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("node did not start", row)
		}
		time.Sleep(time.Millisecond)
	}
	if ok, e := s.RequestSkipNode(context.Background(), run.ID, "wait"); e != nil || !ok {
		t.Fatal(ok, e)
	}
	if _, e := s.Cancel(context.Background(), run.ID); e != nil {
		t.Fatal(e)
	}
	awaitOwnedExit(t, s, run.ID)
	if s.consumeSkip(run.ID, "wait") {
		t.Fatal("canceled run retained a skip marker after its driver joined")
	}
}
