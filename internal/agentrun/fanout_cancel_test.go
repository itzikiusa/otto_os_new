package agentrun

import (
	"context"
	"sync/atomic"
	"testing"
)

func TestFanoutIndependentCancellationWaitsEveryReviewerBeforeOneCheck(t *testing.T) {
	var finished, checks atomic.Int32
	states := 0
	reviewers := []Reviewer[int]{func(ctx context.Context) (int, error) {
		if ctx.Err() != nil {
			t.Error("flag canceled reviewer context")
		}
		finished.Add(1)
		return 1, nil
	}, func(ctx context.Context) (int, error) {
		if ctx.Err() != nil {
			t.Error("flag canceled reviewer context")
		}
		finished.Add(1)
		return 2, nil
	}}
	out := RunFanoutUntil(context.Background(), reviewers, 0, func() bool {
		checks.Add(1)
		if finished.Load() != 2 || states != 4 {
			t.Error("predicate preceded all reviewer settlement/state events")
		}
		return true
	}, func(context.Context, []IndexedResult[int]) (int, error) {
		t.Error("canceled fanout started summarizer")
		return 0, nil
	}, func([]IndexedResult[int]) int { t.Error("canceled fanout started fallback"); return 0 }, func(Slot, SlotState) { states++ })
	if out != nil || checks.Load() != 1 {
		t.Fatalf("cancel result %#+v checks=%d", out, checks.Load())
	}
}
func TestFanoutIndependentCancellationHasNoLateSummaryCheck(t *testing.T) {
	flag := false
	checks := 0
	out := RunFanoutUntil(context.Background(), []Reviewer[int]{func(context.Context) (int, error) { return 7, nil }}, 1, func() bool { checks++; return flag }, func(ctx context.Context, rows []IndexedResult[int]) (int, error) {
		flag = true
		if ctx.Err() != nil {
			t.Error("independent flag became context cancellation")
		}
		return rows[0].Value * 2, nil
	}, func([]IndexedResult[int]) int { t.Error("valid summary replaced"); return 0 }, nil)
	if out == nil || out.Summary.Value != 14 || checks != 1 {
		t.Fatalf("late flag replaced source completed summary %#+v checks=%d", out, checks)
	}
}
func TestFanoutIndependentCancellationPrecedesFallbackAndEmptyQuorum(t *testing.T) {
	checks := 0
	out := RunFanoutUntil(context.Background(), []Reviewer[int]{func(context.Context) (int, error) { return 7, nil }}, 2, func() bool { checks++; return false }, func(context.Context, []IndexedResult[int]) (int, error) { t.Error("quorum bypassed"); return 0, nil }, func(rows []IndexedResult[int]) int { return rows[0].Value }, nil)
	if out == nil || out.Summary.Value != 7 || out.Summary.Error != nil || checks != 1 {
		t.Fatalf("fallback %#+v checks=%d", out, checks)
	}
	out = RunFanoutUntil(context.Background(), []Reviewer[int]{}, 0, func() bool { return true }, func(context.Context, []IndexedResult[int]) (int, error) {
		t.Error("empty canceled summary ran")
		return 0, nil
	}, func([]IndexedResult[int]) int { t.Error("empty canceled fallback ran"); return 0 }, nil)
	if out != nil {
		t.Fatal("empty canceled fanout returned result")
	}
}
