package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"otto/internal/core"
)

func TestWorkflowImmediateTriggerClaimKeepsSavedRevisionAndRejectsStaleSpec(t *testing.T) {
	for _, fixture := range []struct {
		kind, old, edit string
	}{
		{"event", `{"event_kind":"review_changed","filter_json":{"status":"done"},"prompt":"stale fixture"}`, `{"event_kind":"review_changed","filter_json":{"status":"running"},"prompt":"current fixture"}`},
		{"webhook", `{"token":"private-old-token","prompt":"stale fixture"}`, `{"token":"private-new-token","prompt":"current fixture"}`},
	} {
		t.Run(fixture.kind, func(t *testing.T) {
			_, svc, store := triggerRuntimeFixture(t)
			ctx := context.Background()
			wf := triggerWorkflow(t, store, "w", true)
			capture := createRuntimeTrigger(t, svc, wf, fixture.kind, fixture.old)
			spec := json.RawMessage(fixture.edit)
			current, err := svc.o.Triggers.Update(ctx, capture.ID, &spec, nil, strPtr("u"))
			if err != nil {
				t.Fatal(err)
			}
			assertStale := func(saved WorkflowTrigger) {
				t.Helper()
				run, err := svc.StartTrigger(ctx, saved, wf, json.RawMessage(`{"fixture":"must not be queued"}`))
				var problem core.Error
				if run != nil || !errors.As(err, &problem) || problem.Kind != core.Conflict ||
					problem.Detail != "The trigger changed before the run started" {
					t.Fatalf("stale %s capture returned run=%v and error=%v", fixture.kind, run, err)
				}
				if got := triggerRuns(t, store, wf.ID); len(got) != 0 {
					t.Fatalf("stale %s wrote or queued runs: %v", fixture.kind, got)
				}
			}
			assertStale(capture)
			disabled := false
			if _, err := svc.o.Triggers.Update(ctx, current.ID, nil, &disabled, nil); err != nil {
				t.Fatal(err)
			}
			assertStale(current)
			enabled := true
			fresh, err := svc.o.Triggers.Update(ctx, current.ID, nil, &enabled, nil)
			if err != nil {
				t.Fatal(err)
			}

			later := Graph{Nodes: []Node{{ID: "replacement", Kind: "log"}}}
			updated, err := store.Update(ctx, wf.ID, UpdateRequest{Graph: &later})
			if err != nil || updated.Version != wf.Version+1 {
				t.Fatalf("new graph was not saved: %v", err)
			}
			// The genuine capture still holds the older graph. It has an approval
			// gate, so an accidental re-read of the new graph cannot pass.
			run, err := svc.StartTrigger(ctx, fresh, wf, triggerRunInput(fresh.Spec, fixture.kind, ""))
			if err != nil || run == nil || run.WorkflowVersion == nil || *run.WorkflowVersion != wf.Version ||
				run.CreatedBy != nil || !strings.Contains(string(run.Input), "current fixture") {
				t.Fatalf("current capture lost its revision, trigger input, or authority: %v %v", run, err)
			}
			eventually(t, func() bool {
				current, err := store.GetRun(ctx, run.ID)
				return err == nil && current.WaitingApproval
			})
			if second, err := svc.StartTrigger(ctx, fresh, wf, nil); err != nil || second != nil {
				t.Fatalf("active run did not exclude duplicate admission: %v %v", second, err)
			}
			if got := triggerRuns(t, store, wf.ID); len(got) != 1 || got[0].ID != run.ID {
				t.Fatalf("wrong durable run set: %v", got)
			}
		})
	}
}
