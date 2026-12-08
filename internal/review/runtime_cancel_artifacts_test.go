//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestRuntimeJoinedCancellationRemovesPromptsWrittenAfterEarlySweep(t *testing.T) {
	r, q, pool := newReviewRuntimeFixture(t)
	release, e := pool.Acquire(context.Background())
	must(t, e)
	defer release()
	reached, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(proceed) }) }
	defer unblock()
	// Pause the actual second prompt write, after source stagger. Every worker
	// remains behind the real semaphore, so no executable can start in this test.
	r.beforePrompt = func(index uint64) {
		if index == 1 {
			close(reached)
			<-proceed
		}
	}
	done := make(chan error, 1)
	go func() { done <- r.RunReview(context.Background(), q) }()
	select {
	case <-reached:
	case <-time.After(4 * time.Second):
		t.Fatal("actual second prompt boundary not reached")
	}
	must(t, r.Cancel(context.Background(), q.ReviewID))
	// The endpoint's early sweep has completed. A later accepted writer must be
	// reclaimed by the joined attempt owner before that owner returns.
	unblock()
	select {
	case e := <-done:
		must(t, e)
	case <-time.After(3 * time.Second):
		t.Fatal("canceled workers did not join")
	}
	for i := range uint64(3) {
		prompt, e := r.o.Reviews.GetAgentPrompt(context.Background(), q.ReviewID, i)
		must(t, e)
		if prompt != nil {
			t.Fatalf("canceled prompt %d was resurrected after early sweep", i)
		}
	}
	diff, e := r.o.Reviews.GetDiff(context.Background(), q.ReviewID)
	must(t, e)
	if diff != nil {
		t.Fatal("canceled durable diff retained")
	}
}
