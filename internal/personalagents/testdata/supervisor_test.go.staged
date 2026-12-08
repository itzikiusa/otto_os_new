package personalagents

import (
	"context"
	"otto/internal/personalagentsrepo"
	"testing"
	"time"
)

func TestSupervisorStopDuringActualBlockedListAdmitsNothing(t *testing.T) {
	s, r, store, agent, _ := engineFixture(t)
	ctx := context.Background()
	_, e := r.CreateSchedule(ctx, personalagentsrepo.NewAgentSchedule{AgentID: agent.ID, Schedule: []byte(`{"cadence":"interval","every_min":5}`), Timezone: "UTC", Directive: "private", Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	store.Reader.SetMaxOpenConns(1)
	conn, e := store.Reader.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	before := store.Reader.Stats().WaitCount
	sup, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- s.Tick(sup) }()
	deadline := time.After(time.Second)
	for store.Reader.Stats().WaitCount == before {
		select {
		case <-deadline:
			t.Fatal("not actually blocked in list")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	conn.Close()
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	if e = s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	runs, e := r.ListRuns(ctx, agent.ID, 10)
	if e != nil || len(runs) != 0 || AgentInFlight(agent.ID) {
		t.Fatal("stopped scan admitted", runs, e)
	}
}
func TestProactiveStopAfterRealQueuedAdmitRestoresCapturedGoalBudget(t *testing.T) {
	s, r, store, agent, _ := engineFixture(t)
	ctx := context.Background()
	cfg := personalagentsrepo.AgentAutonomy{Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 2, MaxMinutes: 1}, Goals: []personalagentsrepo.StandingGoal{{ID: "private-goal", Text: "inspect", Enabled: true}}}
	if e := r.SaveAutonomy(ctx, agent.ID, cfg); e != nil {
		t.Fatal(e)
	}
	store.Writer.SetMaxOpenConns(1)
	conn, e := store.Writer.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	before := store.Writer.Stats().WaitCount
	sup, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- s.Tick(sup) }()
	deadline := time.After(2 * time.Second)
	for !AgentInFlight(agent.ID) || store.Writer.Stats().WaitCount == before {
		select {
		case <-deadline:
			t.Fatal("goal never reached admit")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	conn.Close()
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	if e = s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	runs, e := r.ListRuns(ctx, agent.ID, 10)
	if e != nil || len(runs) != 1 || runs[0].Status != "error" || runs[0].SessionID != nil || runs[0].Error == nil || *runs[0].Error != personalagentsrepo.StoppedBeforeSession {
		t.Fatal(runs, e)
	}
	got, e := r.Autonomy(ctx, agent.ID)
	if e != nil || got.Goals[0].LastRunAt != nil {
		t.Fatal("stopped admission consumed goal", got, e)
	}
	counts, e := r.CountProactiveRunsSince(ctx, []string{agent.ID}, "2000-01-01T00:00:00+00:00")
	if e != nil || counts[agent.ID] != 0 {
		t.Fatal("stopped admission consumed budget", counts, e)
	}
	var n int
	if e = store.Reader.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}
func TestSupervisorOwnedStartStopAndEngineClose(t *testing.T) {
	s, _, _, _, _ := engineFixture(t)
	ctx := context.Background()
	if e := s.StartSupervisor(); e != nil {
		t.Fatal(e)
	}
	if e := s.StopSupervisor(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.StartSupervisor(); e == nil {
		t.Fatal("closed owner restarted supervisor")
	}
}
