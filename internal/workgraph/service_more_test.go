package workgraph

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/events"
	"testing"
)

func TestRemainingSourceServiceAuditAndQuietPaths(t *testing.T) {
	r, _, svc, sub := fixture(t)
	ctx := context.Background()
	one := mustItem(t, r, up("one"))
	two := mustItem(t, r, up("two"))
	if _, e := svc.AddEdge(ctx, "w1", one.ID, two.ID, RelationFixes); e != nil {
		t.Fatal(e)
	}
	if _, e := svc.IngestEvent(ctx, NewWorkEvent{WorkspaceID: "w1", WorkItemID: one.ID, Actor: ActorAgent, EventType: "tool_call", Payload: json.RawMessage(`{"x":1}`)}); e != nil {
		t.Fatal(e)
	}
	if e := svc.SetCost(ctx, "w1", one.ID, 5); e != nil {
		t.Fatal(e)
	}
	if _, e := sub.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal("quiet path emitted", e)
	}
	if _, e := svc.AddEdgeEmit(ctx, "w1", one.ID, two.ID, RelationFixes, ActorUser); e != nil {
		t.Fatal(e)
	}
	if _, e := sub.TryRecv(); e != nil {
		t.Fatal(e)
	}
	a, e := svc.RequestApproval(ctx, "w1", one.ID, ptr("ship"), "u")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = sub.TryRecv(); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.DecideApproval(ctx, "w1", a.ID, ApprovalRejected, "v", nil); e != nil {
		t.Fatal(e)
	}
	if _, e = sub.TryRecv(); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.PatchItem(ctx, "w1", one.ID, ptr(RiskHigh), ptr("goal"), ptr("result")); e != nil {
		t.Fatal(e)
	}
	if _, e = sub.TryRecv(); e != nil {
		t.Fatal(e)
	}
	audits, e := r.EventsFor(ctx, one.ID, 100)
	if e != nil || len(audits) != 5 {
		t.Fatal(audits, e)
	}
	kinds := map[string]bool{}
	for _, a := range audits {
		kinds[a.EventType] = true
		if a.EventType != "tool_call" && a.Actor != ActorUser {
			t.Fatal(a)
		}
	}
	for _, k := range []string{"tool_call", "edge_added", "approval_requested", "approval_decided", "note"} {
		if !kinds[k] {
			t.Fatal(k)
		}
	}
}
func TestServicePreservesSuccessfulMutationAfterAuditFailure(t *testing.T) {
	r, s, svc, sub := fixture(t)
	execSQL(t, s, "CREATE TRIGGER fail_work_audit BEFORE INSERT ON work_events BEGIN SELECT RAISE(ABORT,'audit unavailable');END")
	item, e := svc.Record(context.Background(), up("s"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetItem(context.Background(), "w1", item.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = sub.TryRecv(); e != nil {
		t.Fatal("source mutation did not emit after best-effort audit failure", e)
	}
	audits, e := r.EventsFor(context.Background(), item.ID, 100)
	if e != nil || len(audits) != 0 {
		t.Fatal(audits, e)
	}
}
