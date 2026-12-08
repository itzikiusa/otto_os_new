package skilleval

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/skillmodel"
	"testing"
	"time"
)

// This is a fail-only injected preparation pause. It proves lock/cancellation
// order, not real Git latency or process cancellation (root owns that gate).
func TestSourceCancellationDoesNotWaitForInjectedRetryDiffAndRechecksStatus(t *testing.T) {
	r, u, v, it := ratingFixture(t)
	ctx := context.Background()
	path := t.TempDir()
	if e := r.o.Evals.SetIterImpl(ctx, it.ID, nil, "fixture", &path); e != nil {
		t.Fatal(e)
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	r.beforeRetryDiff = func(ctx context.Context, _ string) error {
		close(entered)
		select {
		case <-resume:
			return errors.New("injected unavailable read after preparation pause")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	result := make(chan error, 1)
	go func() { _, e := r.RetryValidation(ctx, u, v.ID, it.ID, 0); result <- e }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("retry never entered private preparation")
	}
	cancelCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if e := r.CancelRun(cancelCtx, v.ID); e != nil {
		close(resume)
		<-result
		t.Fatal("cancel waited for retry preparation", e)
	}
	close(resume)
	select {
	case e := <-result:
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.Conflict {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("retry did not recheck")
	}
	saved, e := r.o.Evals.GetEval(ctx, v.ID)
	if e != nil || saved.Status != skillmodel.EvalCancelled || saved.Iterations[0].Agents[0].Status != "done" || r.hasLive(v.ID) {
		t.Fatal(saved, e)
	}
}
