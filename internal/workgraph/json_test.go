package workgraph

import (
	"context"
	"encoding/json"
	"math"
	"testing"
)

func TestSourceValuePayloadMaterializesNumbersAndDuplicateKeys(t *testing.T) {
	r, s, _, _ := fixture(t)
	item := mustItem(t, r, up("json"))
	ev, e := r.AppendEvent(context.Background(), NewWorkEvent{WorkItemID: item.ID, WorkspaceID: "w1", Actor: ActorAgent, EventType: "json", Payload: json.RawMessage(`{"z":1,"a":18446744073709551616,"zero":-0,"exp":1e2,"z":2}`)})
	if e != nil {
		t.Fatal(e)
	}
	var stored string
	if e = s.Reader.QueryRow("SELECT payload_json FROM work_events WHERE id=?", ev.ID).Scan(&stored); e != nil {
		t.Fatal(e)
	}
	if stored != `{"z":2,"a":1.8446744073709552e+19,"zero":-0.0,"exp":100.0}` {
		t.Fatal("source serde_json::Value storage", stored)
	}
	execSQL(t, s, "UPDATE work_events SET payload_json='{\"n\":1e400}' WHERE id=?", ev.ID)
	if _, e = r.EventsFor(context.Background(), item.ID, 10); e == nil {
		t.Fatal("stored out-of-range JSON accepted")
	}
}
func TestSourceNonfiniteCostSerializesNull(t *testing.T) {
	for _, v := range []any{WorkItem{Kind: KindSession, Status: StatusRunning, OwnerKind: ActorUser, RiskLevel: RiskLow, CostSoFar: math.Inf(1)}, GraphNode{Kind: KindSession, Status: StatusRunning, OwnerKind: ActorUser, RiskLevel: RiskLow, CostSoFar: math.Inf(-1)}, MissionSummary{TotalCost: math.NaN()}} {
		raw, e := json.Marshal(v)
		if e != nil {
			t.Fatal("serde f64 must serialize nonfinite as null", e)
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			t.Fatal(string(raw))
		}
		key := "cost_so_far"
		if _, ok := v.(MissionSummary); ok {
			key = "total_cost"
		}
		if string(m[key]) != "null" {
			t.Fatal(string(raw))
		}
	}
}
