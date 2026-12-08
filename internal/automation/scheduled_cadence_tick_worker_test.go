package automation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/chronotime"
)

func tickStrPtr(s string) *string { return &s }

func TestCadenceTickWorkerRealRC6BatchParityPrivacyAndDisabledFallback(t *testing.T) {
	// 1. Disabled toggle returns nil without touching filesystem.
	if got := NewToggledCadenceTickPlanner(false, t.TempDir(), time.Second); got != nil {
		t.Fatal("expected nil tick planner when toggle is disabled")
	}

	now, err := chronotime.ParseRFC3339("2026-03-08T06:45:00Z")
	if err != nil {
		t.Fatal(err)
	}
	const (
		secretPrompt = "syn-tick-prompt-never-crosses-pipe"
		secretDest   = "syn-tick-slack-token-never-crosses-pipe"
		secretName   = "syn-tick-name-never-crosses-pipe"
	)
	batch := []ScheduledTask{
		{
			ID:          "t-once-due",
			WorkspaceID: "ws-private-1",
			Name:        secretName,
			Prompt:      secretPrompt,
			Destination: json.RawMessage(`{"type":"slack","webhook":"` + secretDest + `"}`),
			Schedule:    json.RawMessage(`{"cadence":"once","run_at":"2026-03-08T06:00:00Z","extra_secret":"` + secretDest + `"}`),
			Timezone:    "UTC",
			ArmedAt:     tickStrPtr("2026-03-08T06:30:00Z"),
			CreatedAt:   "2026-03-08T05:00:00Z",
		},
		{
			ID:        "t-interval-not-due",
			Schedule:  json.RawMessage(`{"cadence":"interval","every_min":10}`),
			Timezone:  "UTC",
			LastRunAt: tickStrPtr("2026-03-08T06:42:00Z"),
			CreatedAt: "2026-03-08T05:00:00Z",
		},
		{
			ID:        "t-daily-dst-gap",
			Schedule:  json.RawMessage(`{"cadence":"daily","at":"02:30"}`),
			Timezone:  "America/New_York",
			ArmedAt:   tickStrPtr("2026-03-08T05:00:00Z"),
			CreatedAt: "2026-03-08T05:00:00Z",
		},
		{
			ID:        "t-once-served",
			Schedule:  json.RawMessage(`{"cadence":"once","run_at":"2026-03-08T06:00:00Z"}`),
			Timezone:  "UTC",
			LastRunAt: tickStrPtr("2026-03-08T06:00:00Z"),
			CreatedAt: "2026-03-08T05:00:00Z",
		},
		{
			ID:        "t-cron-due-ny",
			Schedule:  json.RawMessage(`{"cadence":"cron","expr":"30 1 * * *"}`),
			Timezone:  "America/New_York",
			CreatedAt: "2026-03-08T05:00:00Z",
		},
	}

	// 2. Verify privacy boundary: prompt, destination, task name, workspace ID, and extra keys never cross worker pipe.
	var captured []byte
	probePlanner := NewProtocolCadenceTickPlanner(func(_ context.Context, frame []byte) ([]byte, error) {
		captured = append([]byte(nil), frame...)
		return []byte(`{"version":1,"output":{"value":[{"due":true,"next":null},{"due":false,"next":"2026-03-08T06:52:00Z"},{"due":false,"next":"2026-03-08T07:00:00Z"},{"due":false,"next":null},{"due":true,"next":null}]}}`), nil
	})
	if _, err := probePlanner(context.Background(), batch, now); err != nil {
		t.Fatalf("protocol batch tick planner failed: %v", err)
	}
	for _, forbidden := range []string{secretPrompt, secretDest, secretName, "ws-private-1", "extra_secret"} {
		if bytes.Contains(captured, []byte(forbidden)) {
			t.Fatalf("tick worker request leaked forbidden marker %q: %s", forbidden, string(captured))
		}
	}

	// 3. Reject scalar reply from older worker, wrong length, and inconsistent due+next.
	for _, bad := range []string{
		`{"version":1,"output":{"value":true}}`,
		`{"version":1,"output":{"value":[{"due":true,"next":null}]}}`,
		`{"version":1,"output":{"value":[{"due":true,"next":"2026-03-08T07:00:00Z"},{"due":false,"next":null},{"due":false,"next":null},{"due":false,"next":null},{"due":true,"next":null}]}}`,
		`{"version":1,"error":"invalid scheduled task tick"}`,
	} {
		p := NewProtocolCadenceTickPlanner(func(context.Context, []byte) ([]byte, error) {
			return []byte(bad), nil
		})
		if _, err := p(context.Background(), batch, now); err == nil {
			t.Fatalf("expected tick worker decline for reply %q", bad)
		}
	}

	// 4. Real installed v0.9.6-rc.6 binary matches native scheduledDue 5/5 across DST and all cadences.
	versionDir := os.Getenv("OTTO_TEST_PA_VERSION_DIR")
	if versionDir == "" {
		versionDir = "/tmp/otto-agy-wails-pa-queue/personal-148/generated/active/personal-agents/versions/v0.9.6-rc.6"
	}
	if _, err := os.Stat(filepath.Join(versionDir, "otto-plugin.json")); err != nil {
		t.Fatalf("pinned installed personal-agents v0.9.6-rc.6 package missing: %v", err)
	}
	realPlans, err := NewValidatedPackageCadenceTickPlanner(versionDir, 3*time.Second)(context.Background(), batch, now)
	if err != nil {
		t.Fatalf("real rc.6 tick worker failed: %v", err)
	}
	if len(realPlans) != len(batch) {
		t.Fatalf("unexpected plan count: got=%d want=%d", len(realPlans), len(batch))
	}
	wantDue := make([]bool, len(batch))
	gotDue := make([]bool, len(batch))
	for i := range batch {
		wantDue[i] = scheduledDue(batch[i], now)
		gotDue[i] = realPlans[i].Due
	}
	if !reflect.DeepEqual(gotDue, wantDue) {
		t.Fatalf("real rc.6 tick worker due flags diverged from native:\nworker=%v\nnative=%v", gotDue, wantDue)
	}

	// 5. ScheduledService.Tick with disabled tasks invokes planner 0 times, and refusing planner falls back cleanly preserving disabled/future task state.
	baseSvc, opts := scheduledServiceFixture(t)
	_ = baseSvc
	var calls atomic.Int32
	opts.CadenceTickPlanner = func(context.Context, []ScheduledTask, chronotime.Time) ([]CadenceTaskTickPlan, error) {
		calls.Add(1)
		return nil, errors.New("disabled runtime refused")
	}
	svc, err := NewScheduledService(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)

	ws, err := opts.Workspaces.Create(context.Background(), "P430b Tick WS", t.TempDir(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	disabledTask, err := opts.Tasks.Create(context.Background(), NewScheduledTask{
		WorkspaceID: ws.ID,
		Name:        "Disabled Task",
		Kind:        "agent_prompt",
		Prompt:      "never run",
		Provider:    "shell",
		Schedule:    json.RawMessage(`{"cadence":"once","run_at":"2020-01-01T00:00:00Z"}`),
		Timezone:    "UTC",
		Destination: json.RawMessage(`{"type":"none"}`),
		Sandbox:     "none",
		Enabled:     false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("tick with only disabled tasks failed: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 planner calls when all tasks are disabled, got %d", calls.Load())
	}

	futureTask, err := opts.Tasks.Create(context.Background(), NewScheduledTask{
		WorkspaceID: ws.ID,
		Name:        "Future Enabled Task",
		Kind:        "agent_prompt",
		Prompt:      "never run",
		Provider:    "shell",
		Schedule:    json.RawMessage(`{"cadence":"once","run_at":"2090-01-01T00:00:00Z"}`),
		Timezone:    "UTC",
		Destination: json.RawMessage(`{"type":"none"}`),
		Sandbox:     "none",
		Enabled:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	disabledBefore, err := opts.Tasks.Get(context.Background(), disabledTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	futureBefore, err := opts.Tasks.Get(context.Background(), futureTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("tick with refusing planner fallback failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected refusing planner to be consulted once for 1 enabled task, got %d", calls.Load())
	}
	disabledAfter, err := opts.Tasks.Get(context.Background(), disabledTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	futureAfter, err := opts.Tasks.Get(context.Background(), futureTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(disabledAfter, disabledBefore) || !reflect.DeepEqual(futureAfter, futureBefore) {
		t.Fatal("task state mutated during refused-planner tick fallback")
	}
	if runs, err := opts.Tasks.ListRuns(context.Background(), disabledTask.ID, 10); err != nil || len(runs) != 0 {
		t.Fatalf("disabled task admitted run: len=%d err=%v", len(runs), err)
	}
	if runs, err := opts.Tasks.ListRuns(context.Background(), futureTask.ID, 10); err != nil || len(runs) != 0 {
		t.Fatalf("future task admitted run under refusing-planner fallback: len=%d err=%v", len(runs), err)
	}
}
