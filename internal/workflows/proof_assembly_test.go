package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/events"
	"otto/internal/proof"
	"testing"
)

func TestWorkflowProofRequiresSameActualSelectedStoreAndBus(t *testing.T) {
	s, store, _, _ := workflowService(t)
	_, foreign, _, _ := workflowService(t)
	authority, e := proof.New(proof.Options{Store: store.db, Events: s.o.Events})
	if e != nil {
		t.Fatal(e)
	}
	opts := s.o
	opts.Proof = authority
	owned, e := NewService(opts)
	if e != nil {
		t.Fatal(e)
	}
	owned.Close()
	bus, _ := events.NewBus(8)
	defer bus.Close()
	for _, bad := range []proof.Options{{Store: foreign.db, Events: s.o.Events}, {Store: store.db, Events: bus}} {
		other, e := proof.New(bad)
		if e != nil {
			t.Fatal(e)
		}
		opts.Proof = other
		if child, e := NewService(opts); e == nil {
			child.Close()
			t.Fatal("foreign proof authority accepted")
		}
	}
	opts.Proof = &proof.Service{}
	if child, e := NewService(opts); e == nil {
		child.Close()
		t.Fatal("zero proof authority accepted")
	}
}
func TestWorkflowProofActualArtifactsPreserveSourceApprovalAndTitleCollisions(t *testing.T) {
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	authority, e := proof.New(proof.Options{Store: store.db, Events: s.o.Events})
	if e != nil {
		t.Fatal(e)
	}
	s.o.Proof = authority
	wf, e := store.Create(ctx, "w", "Evidence", "", "", Graph{Nodes: []Node{{ID: "a", Kind: "log"}, {ID: "b", Kind: "log"}, {ID: "p", Kind: "human_approval", Name: "Approve"}, {ID: "q", Kind: "human_approval", Name: "Second"}, {ID: "missing", Kind: "transform", Name: " "}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := store.CreateRun(ctx, wf.ID, "w", json.RawMessage(`{}`), nil)
	if e != nil {
		t.Fatal(e)
	}
	_, e = store.db.Writer.ExecContext(ctx, "UPDATE workflow_runs SET approved_by='',approval_note='accepted',approved_at='now' WHERE id=?", run.ID)
	if e != nil {
		t.Fatal(e)
	}
	id := s.assembleWorkflowProof(ctx, wf, run.ID, []NodeRunState{{NodeID: "a", Status: NodeSuccess, Output: json.RawMessage(`{"a":1}`)}, {NodeID: "b", Status: NodeError, Output: json.RawMessage(`null`)}})
	if id == nil {
		t.Fatal("actual pack missing")
	}
	arts, e := authority.Repository().ListArtifacts(ctx, *id)
	if e != nil {
		t.Fatal(e)
	}
	if len(arts) != 4 {
		t.Fatalf("source title collision should upsert one log: %#v", arts)
	}
	approvals := 0
	for _, a := range arts {
		switch a.Title {
		case "log":
			if a.Status != proof.ArtifactFailed || a.ContentRef == nil || *a.ContentRef != "null" {
				t.Fatal(a)
			}
		case "human_approval: Approve", "human_approval: Second":
			approvals++
			if a.Status != proof.ArtifactPassed || a.ContentRef == nil || *a.ContentRef != "Approved by " {
				t.Fatal(a)
			}
		case "transform:  ":
			if a.Status != proof.ArtifactInfo || a.ContentRef == nil || *a.ContentRef != "(no output)" {
				t.Fatal(a)
			}
		default:
			t.Fatal(a)
		}
	}
	if approvals != 2 {
		t.Fatal(approvals)
	}
}
