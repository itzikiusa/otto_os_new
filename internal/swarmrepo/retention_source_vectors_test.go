package swarmrepo

import (
	"context"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/retention"
	"testing"
	"time"
)

func sourceOldTimestamp(t *testing.T) chronotime.Time {
	t.Helper()
	v, e := chronotime.FromTime(time.Now().Add(-40 * 24 * time.Hour))
	return sourceValue(t, v, e)
}
func sourceOnceAgent(t *testing.T, r *Repository, s Swarm) SwarmAgent {
	t.Helper()
	raw := json.RawMessage(`{"cadence":"once","run_at":"2026-10-05T09:00:00+00:00","enabled":true}`)
	v, e := r.CreateAgent(context.Background(), agentInput(s.ID, &raw))
	return sourceValue(t, v, e)
}
func sourceOneRunCap(t *testing.T, r *Repository, s Swarm) {
	t.Helper()
	_, e := r.exec(context.Background(), "fixture", "UPDATE swarms SET max_total_runs=1 WHERE id=?", s.ID)
	sourceOK(t, e)
}
func sourcePrune(t *testing.T, r *Repository) {
	t.Helper()
	policy := retention.DefaultPolicy()
	policy.RunHistoryDays = 14
	_, e := retention.New(r.store).Prune(context.Background(), policy)
	sourceOK(t, e)
}
func TestSourceReleasedScheduledOccurrenceDoesNotSpendLifetimeCap(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	s := activeSourceSwarm(t, r)
	sourceOneRunCap(t, r, s)
	fired := "2026-10-05T09:00:01+00:00"
	a := sourceOnceAgent(t, r, s)
	first, e := r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), *a.Schedule, fired)
	sourceOK(t, e)
	if first == nil {
		t.Fatal("first admission missing")
	}
	ok, e := r.ReleaseUnstartedScheduledOccurrence(ctx, first.ID, a.ID, fired, nil)
	sourceOK(t, e)
	sourceEq(t, ok, true)
	n, e := r.TotalRunCount(ctx, s.ID)
	sourceOK(t, e)
	sourceEq(t, n, int64(0))
	spend, e := r.SwarmSpend(ctx, s.ID)
	sourceOK(t, e)
	sourceEq(t, spend.TotalRuns, int64(0))
	a, e = r.GetAgent(ctx, a.ID)
	sourceOK(t, e)
	second, e := r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), *a.Schedule, fired)
	sourceOK(t, e)
	if second == nil {
		t.Fatal("second admission missing")
	}
	ok, e = r.ReleaseUnstartedScheduledOccurrence(ctx, second.ID, a.ID, fired, nil)
	sourceOK(t, e)
	sourceEq(t, ok, true)
	_, e = r.exec(ctx, "fixture", "UPDATE swarm_runs SET finished_at=? WHERE swarm_id=?", sourceOldTimestamp(t).RFC3339(), s.ID)
	sourceOK(t, e)
	sourcePrune(t, r)
	spend, e = r.SwarmSpend(ctx, s.ID)
	sourceOK(t, e)
	sourceEq(t, spend.TotalRuns, int64(0))
	a, e = r.GetAgent(ctx, a.ID)
	sourceOK(t, e)
	third, e := r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), *a.Schedule, fired)
	sourceOK(t, e)
	if third == nil {
		t.Fatal("post-prune admission missing")
	}
	spent := activeSourceSwarm(t, r)
	sourceOneRunCap(t, r, spent)
	run := sourceRun(t, r, spent.ID, "started-agent", nil)
	old := sourceOldTimestamp(t)
	_, e = r.UpdateRun(ctx, run.ID, RunPatch{Status: ptr("done"), SessionID: ptr(ptr("sess")), FinishedAt: ptr(&old)})
	sourceOK(t, e)
	spend, e = r.SwarmSpend(ctx, spent.ID)
	sourceOK(t, e)
	sourceEq(t, spend.TotalRuns, int64(1))
	spentAgent := sourceOnceAgent(t, r, spent)
	if _, e = r.ReserveScheduledRun(ctx, scheduledInput(spent.ID, spentAgent.ID), *spentAgent.Schedule, fired); e == nil {
		t.Fatal("spent admitted before prune")
	}
	sourcePrune(t, r)
	spend, e = r.SwarmSpend(ctx, spent.ID)
	sourceOK(t, e)
	sourceEq(t, spend.TotalRuns, int64(1))
	if _, e = r.ReserveScheduledRun(ctx, scheduledInput(spent.ID, spentAgent.ID), *spentAgent.Schedule, fired); e == nil {
		t.Fatal("spent admitted after prune")
	}
	nullErr := activeSourceSwarm(t, r)
	sourceOneRunCap(t, r, nullErr)
	nullAgent := sourceOnceAgent(t, r, nullErr)
	ordinary, e := r.CreateRun(ctx, scheduledInput(nullErr.ID, nullAgent.ID))
	sourceOK(t, e)
	_, e = r.UpdateRun(ctx, ordinary.ID, RunPatch{Status: ptr("stopped"), Error: ptr[*string](nil), SessionID: ptr[*string](nil), FinishedAt: ptr(&old)})
	sourceOK(t, e)
	var stored *string
	sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT error FROM swarm_runs WHERE id=?", ordinary.ID).Scan(&stored))
	sourceEq(t, stored, (*string)(nil))
	n, e = r.TotalRunCount(ctx, nullErr.ID)
	sourceOK(t, e)
	sourceEq(t, n, int64(1))
	spend, e = r.SwarmSpend(ctx, nullErr.ID)
	sourceOK(t, e)
	sourceEq(t, spend.TotalRuns, int64(1))
	if _, e = r.ReserveScheduledRun(ctx, scheduledInput(nullErr.ID, nullAgent.ID), *nullAgent.Schedule, fired); e == nil {
		t.Fatal("NULL error admitted before prune")
	}
	sourcePrune(t, r)
	spend, e = r.SwarmSpend(ctx, nullErr.ID)
	sourceOK(t, e)
	sourceEq(t, spend.TotalRuns, int64(1))
	if _, e = r.ReserveScheduledRun(ctx, scheduledInput(nullErr.ID, nullAgent.ID), *nullAgent.Schedule, fired); e == nil {
		t.Fatal("NULL error admitted after prune")
	}
}
func TestSourceNullErrorStoppedScheduledRunStillSpendsLifetimeCap(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	fired := "2026-10-05T09:00:01+00:00"
	for _, reason := range []*string{nil, ptr("boom")} {
		s := activeSourceSwarm(t, r)
		sourceOneRunCap(t, r, s)
		a := sourceOnceAgent(t, r, s)
		ordinary, e := r.CreateRun(ctx, scheduledInput(s.ID, a.ID))
		sourceOK(t, e)
		old := sourceOldTimestamp(t)
		_, e = r.UpdateRun(ctx, ordinary.ID, RunPatch{Status: ptr("stopped"), Error: ptr(reason), SessionID: ptr[*string](nil), FinishedAt: ptr(&old)})
		sourceOK(t, e)
		spend, e := r.SwarmSpend(ctx, s.ID)
		sourceOK(t, e)
		sourceEq(t, spend.TotalRuns, int64(1))
		n, e := r.TotalRunCount(ctx, s.ID)
		sourceOK(t, e)
		sourceEq(t, n, int64(1))
		if _, e = r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), *a.Schedule, fired); e == nil {
			t.Fatal("ordinary stopped admitted before prune")
		}
		sourcePrune(t, r)
		spend, e = r.SwarmSpend(ctx, s.ID)
		sourceOK(t, e)
		sourceEq(t, spend.TotalRuns, int64(1))
		if _, e = r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), *a.Schedule, fired); e == nil {
			t.Fatal("ordinary stopped admitted after prune")
		}
	}
}
