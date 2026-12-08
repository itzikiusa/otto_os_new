package runtime

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/swarmrepo"
	"testing"
	"time"
)

func TestSwarmBudgetSourcePrecedenceEqualityAndClock(t *testing.T) {
	now := chronotime.Now()
	started, _ := now.CheckedAdd(chronotime.DeltaFromDuration(-10 * time.Second))
	row := swarmrepo.Swarm{MaxCostUSD: valuePointer(2.5), MaxRuntimeSecs: valuePointer(int64(10)), MaxTotalRuns: valuePointer(int64(3)), RunStartedAt: &started}
	spend := swarmrepo.SwarmSpend{CostUSD: 2.5, TotalRuns: 3}
	if why := swarmBudgetReason(row, spend, now); why == nil || *why != "cost budget reached ($2.50/$2.50)" {
		t.Fatal(why)
	}
	row.MaxCostUSD = nil
	if why := swarmBudgetReason(row, spend, now); why == nil || *why != "runtime budget reached (10s/10s)" {
		t.Fatal(why)
	}
	row.RunStartedAt = nil
	if why := swarmBudgetReason(row, spend, now); why == nil || *why != "run budget reached (3/3 runs)" {
		t.Fatal(why)
	}
	future, _ := now.CheckedAdd(chronotime.DeltaFromDuration(time.Hour))
	row.RunStartedAt = &future
	row.MaxTotalRuns = nil
	if why := swarmBudgetReason(row, spend, now); why != nil {
		t.Fatal("future start spent negative time", why)
	}
	row.MaxRuntimeSecs = valuePointer(int64(0))
	if why := swarmBudgetReason(row, spend, now); why == nil || *why != "runtime budget reached (0s/0s)" {
		t.Fatal(why)
	}
}
func TestConcreteSwarmBudgetUsesLifetimeSpendAndPausedReadFailureGates(t *testing.T) {
	o, _ := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	r := metaRequest(t, o)
	row, e := o.Repository.GetSwarm(ctx, r.SwarmID)
	if e != nil {
		t.Fatal(e)
	}
	if !h.IsOverBudget(ctx, row.ID) {
		t.Fatal("new paused source swarm admitted verification", row.Status)
	}
	if e = o.Repository.SetSwarmStatus(ctx, row.ID, "active"); e != nil {
		t.Fatal(e)
	}
	if h.IsOverBudget(ctx, row.ID) {
		t.Fatal("unlimited active swarm blocked")
	}
	if _, e = o.Repository.UpdateSwarm(ctx, row.ID, swarmrepo.SwarmPatch{MaxTotalRuns: valuePointer(valuePointer(int64(1)))}); e != nil {
		t.Fatal(e)
	}
	if _, e = o.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: row.WorkspaceID, SwarmID: row.ID, AgentID: r.AgentID, Kind: "task", Trigger: "manual"}); e != nil {
		t.Fatal(e)
	}
	if !h.IsOverBudget(ctx, row.ID) {
		t.Fatal("lifetime cap ignored")
	}
	if !h.IsOverBudget(ctx, "missing") {
		t.Fatal("missing swarm admitted verification")
	}
	if e = o.Repository.SetSwarmStatus(ctx, row.ID, "paused"); e != nil {
		t.Fatal(e)
	}
	if !h.IsOverBudget(ctx, row.ID) {
		t.Fatal("paused swarm admitted verification")
	}
}
