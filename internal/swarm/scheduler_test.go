package swarm

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/swarmrepo"
	"testing"
)

func TestScheduleGatesAndRebalanceSourceDecisions(t *testing.T) {
	space := " "
	empty := ""
	for _, v := range []struct {
		status       string
		reason       *string
		verify, want bool
	}{{"active", nil, false, true}, {"active", &empty, false, true}, {"active", &space, false, false}, {"paused", nil, false, false}, {"active", nil, true, false}} {
		if ScheduledTurnOpen(v.status, v.reason, v.verify) != v.want {
			t.Fatal(v)
		}
	}
	n := int64(1)
	busy := false
	if !ScheduleSlotOpen(&n, &busy, 2) || ScheduleSlotOpen(nil, &busy, 2) || ScheduleSlotOpen(&n, nil, 2) || ScheduleSlotOpen(&n, &busy, 1) {
		t.Fatal("failed read/parallel cap opened")
	}
	a := swarmrepo.SwarmAgent{ID: "a", Status: "active", Title: "API API", Specialization: "数据库"}
	b := swarmrepo.SwarmAgent{ID: "b", Status: "active", Title: "database"}
	off := swarmrepo.SwarmAgent{ID: "off", Status: "inactive"}
	if AgentFitScore(a, "api 数据库") != 1 {
		t.Fatal("byte length/duplicate source tokens")
	}
	a.Title = "apii apii"
	if AgentFitScore(a, "apii 数据库") != 3 {
		t.Fatal("duplicate fit tokens must count")
	}
	idle := IdleAgents([]swarmrepo.SwarmAgent{a, b, off}, map[string]struct{}{"a": {}}, map[string]struct{}{})
	if len(idle) != 1 || idle[0].ID != "b" {
		t.Fatal(idle)
	}
	own := "a"
	ready := []swarmrepo.SwarmTask{{ID: "stay", AssigneeAgentID: &own}, {ID: "move"}, {ID: "extra"}}
	moves := PlanRebalance(ready, []swarmrepo.SwarmAgent{a, b}, 2, 0)
	if len(moves) != 1 || moves[0].TaskIndex != 1 || moves[0].Agent.ID != "b" {
		t.Fatal(moves)
	}
	if len(PlanRebalance(ready, []swarmrepo.SwarmAgent{a, b}, 2, 2)) != 0 {
		t.Fatal("full board moved work")
	}
}
func TestScheduleSharedCadenceTuesdayDefaultArmFloorAndOnce(t *testing.T) {
	stamp := func(s string) chronotime.Time {
		v, e := chronotime.ParseRFC3339(s)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	now := stamp("2026-10-20T10:00:00Z")
	for _, v := range []struct {
		raw  string
		want bool
	}{{`{"cadence":"weekly","at":"09:00"}`, true}, {`{"cadence":"weekly","at":"09:00","weekday":null}`, false}, {`{"cadence":"daily","at":"09:00","armed_at":"2026-10-20T09:30:00Z"}`, false}, {`{"cadence":"once","run_at":"2026-10-20T09:00:00Z"}`, true}, {`{"cadence":"once","run_at":"2026-10-20T09:00:00Z","last_run":"2026-10-20T09:00:00Z"}`, false}} {
		raw := json.RawMessage(v.raw)
		if ScheduleDue(raw, nil, now) != v.want {
			t.Fatal(v)
		}
	}
}
