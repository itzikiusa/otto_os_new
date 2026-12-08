package sessionmanager

import (
	"context"
	"testing"
	"time"

	"otto/internal/sessionmodel"
)

func TestIdlePolicyCPUHoldSurvivesBothPassesAndTracksProgress(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Settings = idlePolicySettings{"idle_suspend_grace_secs": 0, "max_live_agent_sessions": 1}
	rows := []sessionmodel.Session{idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{"source":"review"}`, true), idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{"source":"review"}`, true)}
	total := uint64(1000)
	calls := 0
	table := func(context.Context) []agentProcRow {
		calls++
		out := []agentProcRow{}
		for i, row := range rows {
			out = append(out, agentProcRow{pid: uint32(4000000000 + i), ppid: uint32(m.LiveHandle(row.ID).PID()), cpu: total})
		}
		return out
	}
	for i := 0; i < 2; i++ {
		freed, err := m.suspendIdleAt(context.Background(), time.Now(), table)
		if err != nil || freed != 0 || m.LiveCount() != 2 {
			t.Fatalf("CPU hold lost in sweep %d: freed=%d live=%d err=%v", i, freed, m.LiveCount(), err)
		}
		if calls != i+1 {
			t.Fatalf("process table sampled more than once per sweep: %d", calls)
		}
		total += 500
	}
	// Stop changing the cumulative CPU baseline; genuine idle becomes eligible.
	total -= 500
	freed, err := m.suspendIdleAt(context.Background(), time.Now(), table)
	if err != nil || freed != 2 {
		t.Fatalf("quiet descendant baseline never reclaimed: freed=%d err=%v", freed, err)
	}
}
func TestIdlePolicyRechecksNewViewerBeforeRetirement(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Settings = idlePolicySettings{"idle_suspend_grace_secs": 0, "max_live_agent_sessions": 0}
	row := idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{"source":"review"}`, true)
	var viewer *AttachGuard
	table := func(context.Context) []agentProcRow { viewer = m.Attach(row.ID); return nil }
	freed, err := m.suspendIdleAt(context.Background(), time.Now(), table)
	if viewer != nil {
		defer viewer.Close()
	}
	if err != nil || freed != 0 || !m.IsLive(row.ID) {
		t.Fatalf("new viewer lost race to sweep: freed=%d live=%v err=%v", freed, m.IsLive(row.ID), err)
	}
}
func TestIdlePolicyOnlyReapsNonresumableBackgroundAtGrace(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Settings = idlePolicySettings{"idle_suspend_grace_secs": 0, "max_live_agent_sessions": 0}
	bg := idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{"source":"review"}`, false)
	fg := idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{}`, false)
	now := time.Now().Add(ReapUnresumableGrace)
	n, err := m.suspendIdleAt(context.Background(), now, func(context.Context) []agentProcRow { return nil })
	if err != nil || n != 1 || m.IsLive(bg.ID) || !m.IsLive(fg.ID) {
		t.Fatalf("nonresumable reap: freed=%d bg=%v fg=%v err=%v", n, m.IsLive(bg.ID), m.IsLive(fg.ID), err)
	}
	row, err := repo.Get(context.Background(), bg.ID)
	if err != nil || row.Status != sessionmodel.Exited {
		t.Fatalf("reap must be exited, not falsely resumable: %s %v", row.Status, err)
	}
}
func TestIdlePolicyUnsignedAndTimeOverflowBoundaries(t *testing.T) {
	for _, value := range []any{-1, 1.5, "0", true} {
		if _, ok := idleUnsigned(value); ok {
			t.Fatalf("invalid unsigned setting accepted: %#v", value)
		}
	}
	if idleElapsedAtLeast(time.Now(), time.Now().Add(-time.Hour), ^uint64(0)) {
		t.Fatal("overflowed setting made live session immediately eligible")
	}
	age := ReapUnresumableGrace
	open := true
	if idleFreshTurn(&open, &age) {
		t.Fatal("stale open transcript pins process forever")
	}
	age -= time.Nanosecond
	if !idleFreshTurn(&open, &age) {
		t.Fatal("fresh open transcript hold lost")
	}
}
func TestIdleMaintenanceCanceledOwnerNeverConsumesTick(t *testing.T) {
	// A nil manager would panic if cancellation admitted a sweep. Ready tick and
	// ready cancellation exercise the post-select cancellation guard directly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ticks := make(chan time.Time, 1)
	ticks <- time.Now()
	var m *Manager
	m.runIdleMaintenance(ctx, ticks)
}
