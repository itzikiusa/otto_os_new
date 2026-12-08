package personalagents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/chronotime"
	"otto/internal/personalagentsrepo"
)

func pStr(s string) *string { return &s }

func TestProactiveWorkerRealRC6ParityPrivacyAndInvariants(t *testing.T) {
	// 1. Toggle disabled returns nil without touching filesystem.
	if got := NewToggledProactivePlanner(false, t.TempDir(), time.Second); got != nil {
		t.Fatal("expected nil proactive planner when toggle is disabled")
	}
	if got := NewToggledProactivePlanner(true, filepath.Join(t.TempDir(), "missing"), time.Second); got != nil {
		t.Fatal("expected nil proactive planner when versionDir is missing")
	}

	now, err := chronotime.ParseRFC3339("2026-10-03T12:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	const (
		secretGoalText = "syn-proactive-goal-text-never-crosses-pipe"
		secretGoalID   = "syn-goal-id-never-crosses-pipe"
		secretRule     = "syn-rule-never-crosses-pipe"
	)

	// Exact 8-case corpus matching otto-plugin-personal-agents TestProactivePlanAppliesBudgetSpacingAndStableGoalOrder.
	inputs := []ProactivePlanInput{
		{
			Used: 0,
			Autonomy: personalagentsrepo.AgentAutonomy{
				Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 4, MaxMinutes: 15},
				Rules:     []personalagentsrepo.AgentRule{{ID: "r1", Text: secretRule}},
				Goals: []personalagentsrepo.StandingGoal{
					{ID: "g0", Text: secretGoalText, Enabled: true, LastRunAt: pStr("2026-10-02T06:00:00Z")},
					{ID: "g1", Text: "older", Enabled: true, LastRunAt: pStr("2026-10-02T01:00:00Z")},
					{ID: "g-disabled", Text: "ignored disabled", Enabled: false, LastRunAt: nil},
					{ID: "g-blank", Text: "   ", Enabled: true, LastRunAt: nil},
					{ID: secretGoalID, Text: "first never-run", Enabled: true, LastRunAt: nil},
					{ID: "g3", Text: "second never-run", Enabled: true, LastRunAt: nil},
				},
			},
		},
		{
			Used: 0,
			Autonomy: personalagentsrepo.AgentAutonomy{
				Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 4, MaxMinutes: 15},
				Goals: []personalagentsrepo.StandingGoal{
					{ID: "a0", Text: "recent", Enabled: true, LastRunAt: pStr("2026-10-03T06:00:00Z")},
					{ID: "a1", Text: "oldest", Enabled: true, LastRunAt: pStr("2026-10-02T10:00:00Z")},
				},
			},
		},
		{
			Used: 0,
			Autonomy: personalagentsrepo.AgentAutonomy{
				Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 4, MaxMinutes: 15},
				Goals: []personalagentsrepo.StandingGoal{
					{ID: "b0", Text: "too recent", Enabled: true, LastRunAt: pStr("2026-10-03T06:00:00.001Z")},
					{ID: "b1", Text: "unrun", Enabled: true, LastRunAt: nil},
				},
			},
		},
		{
			Used: 4,
			Autonomy: personalagentsrepo.AgentAutonomy{
				Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 4, MaxMinutes: 15},
				Goals:     []personalagentsrepo.StandingGoal{{ID: "c0", Text: "exhausted", Enabled: true}},
			},
		},
		{
			Used: 0,
			Autonomy: personalagentsrepo.AgentAutonomy{
				Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 4, MaxMinutes: 15},
				Goals: []personalagentsrepo.StandingGoal{
					{ID: "d0", Text: "future stamp", Enabled: true, LastRunAt: pStr("2026-10-03T13:00:00Z")},
					{ID: "d1", Text: "unrun", Enabled: true},
				},
			},
		},
		{
			Used: 1,
			Autonomy: personalagentsrepo.AgentAutonomy{
				Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 0, MaxMinutes: 15},
				Goals:     []personalagentsrepo.StandingGoal{{ID: "e0", Text: "clamped 1/day exhausted", Enabled: true}},
			},
		},
		{
			Used: 23,
			Autonomy: personalagentsrepo.AgentAutonomy{
				Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 25, MaxMinutes: 15},
				Goals: []personalagentsrepo.StandingGoal{
					{ID: "f0", Text: "tie first", Enabled: true, LastRunAt: pStr("2026-10-03T11:00:00Z")},
					{ID: "f1", Text: "tie second", Enabled: true, LastRunAt: pStr("2026-10-03T11:00:00Z")},
				},
			},
		},
		{
			Used: 0,
			Autonomy: personalagentsrepo.AgentAutonomy{
				Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 6, MaxMinutes: 15},
				Goals:     []personalagentsrepo.StandingGoal{},
			},
		},
	}

	// 2. Privacy check: goal text, goal IDs, rules never cross the worker pipe.
	var captured []byte
	probePlanner := NewProtocolProactivePlanner(func(_ context.Context, frame []byte) ([]byte, error) {
		captured = append([]byte(nil), frame...)
		return []byte(`{"version":1,"output":{"value":[2,1,null,null,null,null,0,null]}}`), nil
	})
	if _, err := probePlanner(context.Background(), inputs, now); err != nil {
		t.Fatalf("protocol proactive planner failed: %v", err)
	}
	for _, forbidden := range []string{secretGoalText, secretGoalID, secretRule, "ignored disabled", "first never-run"} {
		if bytes.Contains(captured, []byte(forbidden)) {
			t.Fatalf("proactive worker request leaked forbidden text %q: %s", forbidden, string(captured))
		}
	}

	// 3. Real pinned frozen v0.9.6-rc.6 worker (833b3dec...) matches native NextProactiveGoal 8/8.
	versionDir := os.Getenv("OTTO_TEST_PA_VERSION_DIR")
	if versionDir == "" {
		versionDir = "/tmp/otto-agy-wails-pa-queue/personal-148/generated/active/personal-agents/versions/v0.9.6-rc.6"
	}
	if _, err := os.Stat(filepath.Join(versionDir, "otto-plugin.json")); err != nil {
		t.Fatalf("pinned installed personal-agents v0.9.6-rc.6 package missing: %v", err)
	}
	gotWorker, err := NewValidatedPackageProactivePlanner(versionDir, 3*time.Second)(context.Background(), inputs, now)
	if err != nil {
		t.Fatalf("real rc.6 proactive worker failed: %v", err)
	}
	wantNative := make([]*string, len(inputs))
	for i, in := range inputs {
		wantNative[i] = NextProactiveGoal(in.Autonomy, in.Used, now)
	}
	if !reflect.DeepEqual(gotWorker, wantNative) {
		t.Fatalf("real rc.6 proactive worker diverged from native:\nworker=%+v\nnative=%+v", gotWorker, wantNative)
	}
	if gotWorker[0] == nil || *gotWorker[0] != secretGoalID || gotWorker[1] == nil || *gotWorker[1] != "a1" || gotWorker[6] == nil || *gotWorker[6] != "f0" {
		t.Fatalf("unexpected goal IDs selected: [0]=%v [1]=%v [6]=%v", gotWorker[0], gotWorker[1], gotWorker[6])
	}

	// 4. Reject out-of-range index, wrong length, scalar bool, bad version, worker error, and >20 goals.
	for _, bad := range []string{
		`{"version":1,"output":{"value":[99]}}`,
		`{"version":1,"output":{"value":[-1]}}`,
		`{"version":1,"output":{"value":[0,0]}}`,
		`{"version":1,"output":{"value":true}}`,
		`{"version":2,"output":{"value":[0]}}`,
		`{"version":1,"error":"invalid proactive scan"}`,
	} {
		p := NewProtocolProactivePlanner(func(context.Context, []byte) ([]byte, error) {
			return []byte(bad), nil
		})
		if _, err := p(context.Background(), inputs[:1], now); err == nil {
			t.Fatalf("expected proactive worker decline for reply %q", bad)
		}
	}
	tooManyGoals := make([]personalagentsrepo.StandingGoal, maxProactiveStandingGoals+1)
	for i := range tooManyGoals {
		tooManyGoals[i] = personalagentsrepo.StandingGoal{ID: "g", Text: "goal", Enabled: true}
	}
	if _, err := probePlanner(context.Background(), []ProactivePlanInput{{
		Autonomy: personalagentsrepo.AgentAutonomy{Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 4}, Goals: tooManyGoals},
	}}, now); err == nil {
		t.Fatal("expected refusal when standing goals exceed worker bound")
	}

	// 5. Verify child executes with empty env and tampered SHA-256 is refused.
	t.Setenv("OTTO_TEST_PA434_SECRET_ENV", "syn-pa434-env-never-leaks")
	envDir := t.TempDir()
	probeScript := []byte("#!/bin/sh\nif [ -n \"$OTTO_TEST_PA434_SECRET_ENV\" ]; then\n  printf '{\"version\":1,\"error\":\"env leaked\"}\\n'\n  exit 0\nfi\nprintf '{\"version\":1,\"output\":{\"value\":[2]}}\\n'\n")
	seedSyntheticDeliveryPackage(t, envDir, "personal-agents", "probe-proactive", 1, probeScript, "")
	res, err := NewValidatedPackageProactivePlanner(envDir, 2*time.Second)(context.Background(), inputs[:1], now)
	if err != nil || len(res) != 1 || res[0] == nil || *res[0] != secretGoalID {
		t.Fatalf("empty-env proactive probe failed: res=%v err=%v", res, err)
	}
	badSHA := t.TempDir()
	seedSyntheticDeliveryPackage(t, badSHA, "personal-agents", "probe-proactive", 1, probeScript, strings.Repeat("0", 64))
	if _, err := NewValidatedPackageProactivePlanner(badSHA, time.Second)(context.Background(), inputs[:1], now); err == nil {
		t.Fatal("expected sha256 mismatch refusal")
	}
}

func TestProactiveTickStatefulHostOwnershipRealRC6WorkerStopAndDisabledFallback(t *testing.T) {
	versionDir := os.Getenv("OTTO_TEST_PA_VERSION_DIR")
	if versionDir == "" {
		versionDir = "/tmp/otto-agy-wails-pa-queue/personal-148/generated/active/personal-agents/versions/v0.9.6-rc.6"
	}
	if _, err := os.Stat(filepath.Join(versionDir, "otto-plugin.json")); err != nil {
		t.Fatalf("pinned installed personal-agents v0.9.6-rc.6 package missing: %v", err)
	}

	engine, repo, _, agent, _ := engineFixture(t)
	ctx := context.Background()

	// Deterministic no-send + non-process setup: delivery={"type":"none"} and relative CWD
	// so admitted proactive runs settle cleanly in host SQLite without invoking any provider.
	noneDelivery := json.RawMessage(`{"type":"none"}`)
	relCWD := "relative"
	agent, err := repo.Update(ctx, agent.ID, personalagentsrepo.PersonalAgentPatch{Delivery: &noneDelivery, CWD: &relCWD})
	if err != nil {
		t.Fatal(err)
	}

	now, err := chronotime.ParseRFC3339("2026-10-03T12:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	g1Last := "2026-10-03T00:00:00Z"
	cfg := personalagentsrepo.AgentAutonomy{
		Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 4, MaxMinutes: 15},
		Goals: []personalagentsrepo.StandingGoal{
			{ID: "g1", Text: "already ran 12h ago", Enabled: true, LastRunAt: &g1Last},
			{ID: "g2", Text: "never ran — must be selected first", Enabled: true, LastRunAt: nil},
		},
	}
	if err := repo.SaveAutonomy(ctx, agent.ID, cfg); err != nil {
		t.Fatal(err)
	}

	rc6Planner := NewValidatedPackageProactivePlanner(versionDir, 3*time.Second)
	var workerCalls, workerOK atomic.Int32
	engine.o.ProactivePlanner = func(c context.Context, in []ProactivePlanInput, at chronotime.Time) ([]*string, error) {
		workerCalls.Add(1)
		out, perr := rc6Planner(c, in, at)
		if perr == nil {
			workerOK.Add(1)
		}
		return out, perr
	}

	// Gate 1: Pre-stopped supervisor invokes planner 0 times, admits 0 runs, preserves saved goals.
	stoppedCtx, cancelStopped := context.WithCancel(ctx)
	cancelStopped()
	engine.proactiveTick(stoppedCtx, now)
	if workerCalls.Load() != 0 {
		t.Fatalf("stopped supervisor invoked proactive worker: calls=%d", workerCalls.Load())
	}
	if runs, err := repo.ListRuns(ctx, agent.ID, 10); err != nil || len(runs) != 0 {
		t.Fatalf("stopped supervisor admitted runs: len=%d err=%v", len(runs), err)
	}

	// Gate 2: Mid-worker supervisor stop cancels admission after real rc.6 worker returns; 0 runs, goal stamps untouched.
	midStopCtx, cancelMidStop := context.WithCancel(ctx)
	engine.o.ProactivePlanner = func(c context.Context, in []ProactivePlanInput, at chronotime.Time) ([]*string, error) {
		workerCalls.Add(1)
		out, perr := rc6Planner(context.Background(), in, at)
		if perr == nil {
			workerOK.Add(1)
		}
		cancelMidStop()
		return out, perr
	}
	engine.proactiveTick(midStopCtx, now)
	if workerOK.Load() != 1 {
		t.Fatalf("expected 1 real rc.6 proactive worker reply before mid-stop, got ok=%d", workerOK.Load())
	}
	if runs, err := repo.ListRuns(ctx, agent.ID, 10); err != nil || len(runs) != 0 {
		t.Fatalf("mid-worker stopped supervisor admitted runs: len=%d err=%v", len(runs), err)
	}
	autAfterStop, err := repo.Autonomy(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if autAfterStop.Goals[1].LastRunAt != nil {
		t.Fatalf("mid-worker stop unexpectedly stamped g2.last_run_at: %+v", autAfterStop.Goals[1])
	}

	// Gate 3: Live proactiveTick via real rc.6 worker (workerOK == 2) admits g2 through host SQLite authority.
	engine.o.ProactivePlanner = func(c context.Context, in []ProactivePlanInput, at chronotime.Time) ([]*string, error) {
		workerCalls.Add(1)
		out, perr := rc6Planner(c, in, at)
		if perr == nil {
			workerOK.Add(1)
		}
		return out, perr
	}
	engine.proactiveTick(ctx, now)
	if workerOK.Load() != 2 {
		t.Fatalf("expected 2nd real rc.6 proactive worker reply, got ok=%d", workerOK.Load())
	}
	runs, err := repo.ListRuns(ctx, agent.ID, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected 1 admitted proactive run from real rc.6 selection, got len=%d err=%v", len(runs), err)
	}
	settled := waitRun(t, repo, runs[0].ID)
	if settled.Mode != "proactive" || !settled.ReadOnly || settled.GoalID == nil || *settled.GoalID != "g2" || settled.Delivered {
		t.Fatalf("unexpected admitted proactive run state: %+v", settled)
	}
	autAfterAdmit, err := repo.Autonomy(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if autAfterAdmit.Goals[0].LastRunAt == nil || *autAfterAdmit.Goals[0].LastRunAt != g1Last || autAfterAdmit.Goals[1].LastRunAt == nil {
		t.Fatalf("host goal stamp drift after rc.6 selection: %+v", autAfterAdmit.Goals)
	}

	// Gate 4: Disabling proactive invokes planner 0 times and admits 0 new runs; refusing planner falls back cleanly to native.
	cfgDisabled := autAfterAdmit
	cfgDisabled.Proactive.Enabled = false
	if err := repo.SaveAutonomy(ctx, agent.ID, cfgDisabled); err != nil {
		t.Fatal(err)
	}
	callsBeforeDisabled := workerCalls.Load()
	engine.proactiveTick(ctx, now)
	if workerCalls.Load() != callsBeforeDisabled {
		t.Fatalf("disabled proactive agent invoked worker: before=%d after=%d", callsBeforeDisabled, workerCalls.Load())
	}

	// Second agent verifies refused/disabled runtime falls back cleanly to native NextProactiveGoal.
	fallbackIn := personalagentsrepo.NewPersonalAgentDefaults(agent.WorkspaceID, "Native Fallback Proactive Agent")
	fallbackIn.CreatedBy = agent.CreatedBy
	fallbackIn.Delivery = noneDelivery
	fallbackIn.CWD = relCWD
	fallbackAgent, err := repo.Create(ctx, fallbackIn)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveAutonomy(ctx, fallbackAgent.ID, personalagentsrepo.AgentAutonomy{
		Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 4, MaxMinutes: 15},
		Goals:     []personalagentsrepo.StandingGoal{{ID: "native-g1", Text: "fallback goal", Enabled: true}},
	}); err != nil {
		t.Fatal(err)
	}
	var refusedCalls atomic.Int32
	engine.o.ProactivePlanner = func(context.Context, []ProactivePlanInput, chronotime.Time) ([]*string, error) {
		refusedCalls.Add(1)
		return nil, errors.New("disabled installed proactive runtime refused")
	}
	engine.proactiveTick(ctx, now)
	if refusedCalls.Load() != 1 {
		t.Fatalf("expected refusing proactive planner called once, got %d", refusedCalls.Load())
	}
	fbRuns, err := repo.ListRuns(ctx, fallbackAgent.ID, 10)
	if err != nil || len(fbRuns) != 1 {
		t.Fatalf("native fallback did not admit proactive run: len=%d err=%v", len(fbRuns), err)
	}
	fbSettled := waitRun(t, repo, fbRuns[0].ID)
	if fbSettled.Mode != "proactive" || fbSettled.GoalID == nil || *fbSettled.GoalID != "native-g1" || fbSettled.Delivered {
		t.Fatalf("unexpected native-fallback proactive run state: %+v", fbSettled)
	}
}
