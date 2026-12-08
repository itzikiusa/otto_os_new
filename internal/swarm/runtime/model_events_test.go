package runtime

import (
	"context"
	"encoding/json"
	"otto/internal/events"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

func TestRuntimeRunEventRetainsTypedCostAndSelectedRawValue(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	run := w.run(t, "recruit")
	one := 1.0
	raw := json.RawMessage(`{"selected":8.016964310355092e-172,"float":1.0,"integer":1,"unsigned":18446744073709551615}`)
	if _, e := w.h.options.Repository.UpdateRunMaterializedResult(ctx, run.ID, swarmrepo.RunPatch{CostUSD: nullablePointer(&one), Result: nullablePointer(&raw)}); e != nil {
		t.Fatal(e)
	}
	selected, e := w.h.options.Repository.GetRun(ctx, run.ID)
	if e != nil || selected.Result == nil {
		t.Fatal(selected, e)
	}
	sub := w.h.options.Events.Subscribe()
	defer sub.Close()
	w.h.EmitRun(ctx, run.ID)
	event, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	v, ok := event.(events.SwarmRunUpdated)
	if !ok || !strings.Contains(string(v.Run), `"cost_usd":1.0`) || !strings.Contains(string(v.Run), string(*selected.Result)) {
		t.Fatal("runtime source run event lost typed f64/raw boundary", event)
	}
}
func TestRuntimeGoalEventRetainsTypedTarget(t *testing.T) {
	ops, g := concreteVerifyOps(t)
	ctx := context.Background()
	one := 1.0
	if _, e := ops.host.options.Repository.UpdateGoal(ctx, g.ID, swarmrepo.GoalPatch{TargetValue: nullablePointer(&one)}); e != nil {
		t.Fatal(e)
	}
	sub := ops.host.options.Events.Subscribe()
	defer sub.Close()
	ops.emitGoal(ctx, g.ID)
	event, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	v, ok := event.(events.SwarmGoalUpdated)
	if !ok || !strings.Contains(string(v.Goal), `"target_value":1.0`) {
		t.Fatal("runtime source goal event lost typed f64", event)
	}
}
