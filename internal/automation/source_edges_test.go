package automation

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestSourceStoredBooleansUseNonzeroAndBadValueFallsBackNull(t *testing.T) {
	r, s := scheduledFixture(t)
	v := taskFixture(t, r)
	_, e := s.Writer.Exec(`UPDATE scheduled_tasks SET enabled=2,notify_on_change=-1,attach_proof=5,schedule_json='broken',destination_json='1e999' WHERE id=?`, v.ID)
	must(t, e)
	v, e = r.Get(context.Background(), v.ID)
	must(t, e)
	if !v.Enabled || !v.NotifyOnChange || !v.AttachProof || string(v.Schedule) != "null" || string(v.Destination) != "null" {
		t.Fatal(v)
	}
	run, e := r.CreateRun(context.Background(), NewRun{TaskID: v.ID, WorkspaceID: "ws", Trigger: "manual"})
	must(t, e)
	_, e = s.Writer.Exec(`UPDATE scheduled_task_runs SET delivered=2,skipped_delivery=-1 WHERE id=?`, run.ID)
	must(t, e)
	run, e = r.GetRun(context.Background(), run.ID)
	must(t, e)
	if !run.Delivered || !run.SkippedDelivery {
		t.Fatal(run)
	}
}
func TestGoalFloatWireKeepsSourceF64AndNonfiniteNull(t *testing.T) {
	limit := DefaultGoalLoopLimits()
	limit.MaxCostUSD = pointer(2.0)
	raw, e := json.Marshal(limit)
	must(t, e)
	if !strings.Contains(string(raw), `"max_cost_usd":2.0`) {
		t.Fatal(string(raw))
	}
	loop := GoalLoop{CostUSD: math.NaN()}
	raw, e = json.Marshal(loop)
	must(t, e)
	if !strings.Contains(string(raw), `"cost_usd":null`) {
		t.Fatal(string(raw))
	}
	it := GoalLoopIteration{CostUSD: 0}
	raw, e = json.Marshal(it)
	must(t, e)
	if !strings.Contains(string(raw), `"cost_usd":0.0`) {
		t.Fatal(string(raw))
	}
}
func TestGoalEnumsAcceptSourceUnitMapAndRejectUnknown(t *testing.T) {
	var status GoalLoopStatus
	must(t, json.Unmarshal([]byte(`{"draft":null}`), &status))
	if status != GoalDraft {
		t.Fatal(status)
	}
	if json.Unmarshal([]byte(`"future"`), &status) == nil {
		t.Fatal("unknown status")
	}
	var phase GoalLoopPhase
	must(t, json.Unmarshal([]byte(`{"done":null}`), &phase))
	if phase != PhaseDone {
		t.Fatal(phase)
	}
	if json.Unmarshal([]byte(`"future"`), &phase) == nil {
		t.Fatal("unknown phase")
	}
}
func TestScheduledNumericKindsChangeOccurrenceButEquivalentFloatsDoNot(t *testing.T) {
	r, _ := scheduledFixture(t)
	v := taskFixture(t, r)
	a := json.RawMessage(`{"cadence":"interval","every_min":60.0}`)
	v, e := r.Update(context.Background(), v.ID, ScheduledTaskPatch{Schedule: &a})
	must(t, e)
	if v.ScheduleGeneration != 1 {
		t.Fatal(v)
	}
	b := json.RawMessage(`{"every_min":6e1,"cadence":"interval"}`)
	v, e = r.Update(context.Background(), v.ID, ScheduledTaskPatch{Schedule: &b})
	must(t, e)
	if v.ScheduleGeneration != 1 {
		t.Fatal(v)
	}
}

func TestSourceDirectTypedDiagnosticsHaveNoPathPrefix(t *testing.T) {
	var d GoalLoopDefinition
	e := json.Unmarshal([]byte(`{"title":false,"acceptance_criteria":[]}`), &d)
	if e == nil || e.Error() != `invalid type: boolean `+"`false`"+`, expected a string at line 1 column 14` {
		t.Fatal(e)
	}
}
func TestScheduledNullValuePatchDoesNotChangeOccurrence(t *testing.T) {
	r, _ := scheduledFixture(t)
	input := DefaultScheduledTask("ws", "null schedule")
	v, e := r.Create(context.Background(), input)
	must(t, e)
	var explicitNull json.RawMessage
	got, e := r.Update(context.Background(), v.ID, ScheduledTaskPatch{Schedule: &explicitNull})
	must(t, e)
	if got.ScheduleGeneration != v.ScheduleGeneration || got.AdmissionGeneration != v.AdmissionGeneration {
		t.Fatal(got)
	}
}
