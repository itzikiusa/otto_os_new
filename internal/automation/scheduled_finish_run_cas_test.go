package automation

import (
	"context"
	"sync"
	"testing"
)

func TestScheduledFinishRunCompareAndSetDoesNotOverwriteCanceledRun(t *testing.T) {
	r, _ := scheduledFixture(t)
	ctx := context.Background()
	task := taskFixture(t, r)

	// 1) Normal active running run finishes cleanly.
	normalRun, e := r.CreateRun(ctx, NewRun{TaskID: task.ID, WorkspaceID: "ws", Trigger: "manual"})
	must(t, e)
	must(t, r.FinishRun(ctx, normalRun.ID, FinishRun{
		Status:   "succeeded",
		Summary:  "normal completion",
		Attempts: 1,
	}))
	gotNormal, e := r.GetRun(ctx, normalRun.ID)
	must(t, e)
	if gotNormal.Status != "succeeded" || gotNormal.Summary != "normal completion" || gotNormal.FinishedAt == nil {
		t.Fatalf("normal FinishRun did not persist: %+v", gotNormal)
	}

	// 2) Canceled run must NOT be overwritten by a late FinishRun.
	canceledRun, e := r.CreateRun(ctx, NewRun{TaskID: task.ID, WorkspaceID: "ws", Trigger: "schedule"})
	must(t, e)
	fenced, e := r.CancelHandoff(ctx, canceledRun.ID)
	must(t, e)
	if fenced.Status != "canceled" || fenced.FinishedAt == nil {
		t.Fatalf("CancelHandoff did not transition to canceled: %+v", fenced)
	}
	canceledFinishedAt := *fenced.FinishedAt
	must(t, r.FinishRun(ctx, canceledRun.ID, FinishRun{
		Status:    "succeeded",
		Summary:   "late worker output should not clobber cancel",
		Delivered: true,
		Attempts:  2,
	}))
	gotCanceled, e := r.GetRun(ctx, canceledRun.ID)
	must(t, e)
	if gotCanceled.Status != "canceled" {
		t.Fatalf("late FinishRun overwrote canceled status: got %q", gotCanceled.Status)
	}
	if gotCanceled.Summary != "" || gotCanceled.Delivered || gotCanceled.FinishedAt == nil || *gotCanceled.FinishedAt != canceledFinishedAt {
		t.Fatalf("late FinishRun mutated canceled run fields: %+v", gotCanceled)
	}

	// 3) Competing writers (CancelHandoff vs FinishRun) settle on one terminal state without clobbering.
	for i := 0; i < 8; i++ {
		raceRun, e := r.CreateRun(ctx, NewRun{TaskID: task.ID, WorkspaceID: "ws", Trigger: "manual"})
		must(t, e)
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, _ = r.CancelHandoff(ctx, raceRun.ID)
		}()
		go func() {
			defer wg.Done()
			<-start
			_ = r.FinishRun(ctx, raceRun.ID, FinishRun{
				Status:   "succeeded",
				Summary:  "race completion",
				Attempts: 1,
			})
		}()
		close(start)
		wg.Wait()

		settled, e := r.GetRun(ctx, raceRun.ID)
		must(t, e)
		switch settled.Status {
		case "canceled":
			if settled.Summary != "" {
				t.Fatalf("iter %d: canceled run has FinishRun summary %q", i, settled.Summary)
			}
		case "succeeded":
			if settled.Summary != "race completion" {
				t.Fatalf("iter %d: succeeded run missing summary: %+v", i, settled)
			}
		default:
			t.Fatalf("iter %d: unexpected terminal status %q", i, settled.Status)
		}
		wantStatus := settled.Status
		wantSummary := settled.Summary
		must(t, r.FinishRun(ctx, raceRun.ID, FinishRun{
			Status:   "failed",
			Summary:  "second late write",
			Attempts: 3,
		}))
		after, e := r.GetRun(ctx, raceRun.ID)
		must(t, e)
		if after.Status != wantStatus || after.Summary != wantSummary {
			t.Fatalf("iter %d: terminal run mutated after settlement: before=%+v after=%+v", i, settled, after)
		}
	}
}
