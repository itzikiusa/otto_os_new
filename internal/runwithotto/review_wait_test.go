package runwithotto

import (
	"context"
	"otto/internal/events"
	"otto/internal/review"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceReviewOutcomeOnlyTrustsDone(t *testing.T) {
	done := review.ReviewDone
	if e := reviewOutcome(&done, 17); e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		status *review.ReviewStatus
		want   string
	}{{nil, "status unreadable"}, {statusPointer(review.ReviewError), "code review failed"}, {statusPointer(review.ReviewCancelled), "was cancelled"}, {statusPointer(review.ReviewRunning), "still running after 17s"}} {
		if e := reviewOutcome(c.status, 17); e == nil || !strings.Contains(e.Error(), c.want) {
			t.Fatal(c, e)
		}
	}
}
func statusPointer(s review.ReviewStatus) *review.ReviewStatus { return &s }
func TestSourceNoFinishedReviewerReportsNoCounts(t *testing.T) {
	row := func(s string) review.AgentState { return review.AgentState{Status: s} }
	if anyReviewerFinished([]review.AgentState{row("error"), row("error"), row("done")}) {
		t.Fatal("summarizer hid failed reviewers")
	}
	if !anyReviewerFinished([]review.AgentState{row("error"), row("done"), row("done")}) || !anyReviewerFinished([]review.AgentState{row("done")}) || !anyReviewerFinished(nil) {
		t.Fatal("source reviewer exclusions changed")
	}
}
func TestSourceReviewWaitWakesOnlyOnOwnEvent(t *testing.T) {
	bus, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	sub := bus.Subscribe()
	defer sub.Close()
	var ready atomic.Bool
	var checks atomic.Int32
	entered := make(chan struct{}, 1)
	result := make(chan bool, 1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	go func() {
		result <- waitUntilEvent(ctx, sub, "mine", func() bool {
			checks.Add(1)
			select {
			case entered <- struct{}{}:
			default:
			}
			return ready.Load()
		}, time.Hour, time.Second)
	}()
	<-entered
	ready.Store(true)
	_, _ = bus.Publish(events.ReviewChanged{ReviewID: "other", Status: "done"})
	time.Sleep(5 * time.Millisecond)
	if checks.Load() != 1 {
		t.Fatal("unrelated event triggered status read", checks.Load())
	}
	_, _ = bus.Publish(events.ReviewChanged{ReviewID: "mine", Status: "done"})
	select {
	case got := <-result:
		if !got || checks.Load() != 2 {
			t.Fatal(got, checks.Load())
		}
	case <-ctx.Done():
		t.Fatal("own event missed")
	}
}
func TestSourceReviewWaitSafetyDeadlineAndClosedBus(t *testing.T) {
	bus, e := events.NewBus(2)
	if e != nil {
		t.Fatal(e)
	}
	sub := bus.Subscribe()
	defer sub.Close()
	bus.Close()
	var checks atomic.Int32
	start := time.Now()
	got := waitUntilEvent(context.Background(), sub, "mine", func() bool { return checks.Add(1) >= 2 }, 10*time.Millisecond, time.Second)
	if !got || time.Since(start) < 8*time.Millisecond {
		t.Fatal("closed bus spun or missed safety", got, checks.Load())
	}
	sub2 := bus.Subscribe()
	defer sub2.Close()
	checks.Store(0)
	if waitUntilEvent(context.Background(), sub2, "mine", func() bool { checks.Add(1); return false }, time.Second, 15*time.Millisecond) || checks.Load() < 2 {
		t.Fatal("deadline skipped final source check", checks.Load())
	}
}
