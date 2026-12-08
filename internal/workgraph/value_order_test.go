package workgraph

import (
	"context"
	"encoding/json"
	"testing"
)

// The daemon's unified serde_json preserve_order feature is authoritative, as
// already captured by the shared orderedjson source fixtures. Standalone crate
// BTreeMap ordering is not the production daemon's Value representation.
func TestSourceDaemonValueRetainsInsertionOrderOnDisk(t *testing.T) {
	r, s, _, _ := fixture(t)
	item := mustItem(t, r, up("source-value-order"))
	ev, e := r.AppendEvent(context.Background(), NewWorkEvent{WorkItemID: item.ID, WorkspaceID: "w1", Actor: ActorAgent, EventType: "private", Payload: json.RawMessage(`{"z":1,"a":{"q":1,"b":2},"z":3,"tail":-0}`)})
	if e != nil {
		t.Fatal(e)
	}
	var stored string
	if e = s.Reader.QueryRow(`SELECT payload_json FROM work_events WHERE id=?`, ev.ID).Scan(&stored); e != nil {
		t.Fatal(e)
	}
	if stored != `{"z":3,"a":{"q":1,"b":2},"tail":-0.0}` {
		t.Fatal("actual daemon Value order", stored)
	}
}

func TestSourceServiceAuditPayloadKeepsLiteralFieldOrder(t *testing.T) {
	r, _, svc, _ := fixture(t)
	ctx := context.Background()
	one, e := svc.Record(ctx, up("audit-order-one"))
	if e != nil {
		t.Fatal(e)
	}
	two, e := svc.Record(ctx, up("audit-order-two"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = svc.AddEdgeEmit(ctx, "w1", one.ID, two.ID, RelationBlocks, ActorUser); e != nil {
		t.Fatal(e)
	}
	ref := "/private"
	if _, e = svc.AddArtifact(ctx, NewArtifact{WorkItemID: one.ID, WorkspaceID: "w1", Kind: ArtifactFile, Title: "private", Reference: &ref, Payload: json.RawMessage(`{}`)}); e != nil {
		t.Fatal(e)
	}
	reason := "private reason"
	approval, e := svc.RequestApproval(ctx, "w1", one.ID, &reason, "u1")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = svc.PatchItem(ctx, "w1", one.ID, nil, nil, nil); e != nil {
		t.Fatal(e)
	}
	want := map[string]string{"edge_added": `{"to":"` + two.ID + `","relation":"blocks"}`, "artifact_added": `{"kind":"file","title":"private","ref":"/private"}`, "approval_requested": `{"approval_id":"` + approval.ID + `","reason":"private reason","by":"u1"}`, "note": `{"risk":null,"goal_set":false,"result_set":false}`}
	events, e := r.EventsFor(ctx, one.ID, 20)
	if e != nil {
		t.Fatal(e)
	}
	for _, ev := range events {
		if expected, ok := want[ev.EventType]; ok {
			if string(ev.Payload) != expected {
				t.Errorf("source json! literal %s: %s want %s", ev.EventType, ev.Payload, expected)
			}
			delete(want, ev.EventType)
		}
	}
	if len(want) != 0 {
		t.Fatal("missing real source audits", want)
	}
}
