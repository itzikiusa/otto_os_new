package workflows

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestLoopCheckpointRetryUsesOwnedClock(t *testing.T) {
	clock := newFakeClock()
	s, store := clockService(t, clock, 1, fixtureBudgetRows{})
	ctx := context.Background()
	wf, err := store.Create(ctx, "w", "Loop retry", "", "", Graph{Nodes: []Node{{ID: "loop", Kind: "loop", Params: json.RawMessage(`{"max_iterations":1,"steps":[{"kind":"agent_prompt","params":{"prompt":"private request"}}]}`)}}}, "u")
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	for attempt, duration := range []time.Duration{2 * time.Second, 4 * time.Second} {
		eventually(t, func() bool { return clock.hasTimer(duration) })
		cp, err := store.Checkpoint(ctx, r.ID, "loop#1.0")
		if err != nil || cp == nil || cp.Status != NodeError || cp.Attempts != uint32(attempt+1) || cp.Error == nil || !strings.Contains(*cp.Error, "actual managed agent host unavailable") {
			t.Fatal("checkpoint failure must persist before retry", cp, err)
		}
		want := []string{"↻ retry 2/3 in 2000ms", "↻ retry 3/3 in 4000ms"}[attempt]
		if !strings.Contains(strings.Join(cp.Logs, "\n"), want) {
			t.Fatal("checkpoint retry record missing before timer", cp.Logs)
		}
		clock.advance(duration - time.Nanosecond)
		if !clock.hasTimer(time.Nanosecond) {
			t.Fatal("checkpoint retry fired before the source backoff boundary")
		}
		clock.advance(time.Nanosecond)
	}
	_ = awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	cp, err := store.Checkpoint(ctx, r.ID, "loop#1.0")
	if err != nil || cp == nil || cp.Status != NodeError || cp.Attempts != 3 || cp.Error == nil || !strings.Contains(*cp.Error, "actual managed agent host unavailable") {
		t.Fatal("source checkpoint exhaustion changed", cp, err)
	}
}
