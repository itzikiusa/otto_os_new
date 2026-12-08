//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// The source engine's plan assertion uses 1/2/7 reviewers: every cancellation
// flag must exist before the first staggered dispatch. Canceling at that first
// dispatch also proves the remaining staged writes stay owned and joinable.
func TestSourceCancelFlagsRegisteredBeforeStaggeredSpawns(t *testing.T) {
	if ReviewSpawnStagger != 1500*time.Millisecond {
		t.Fatal(ReviewSpawnStagger)
	}
	for _, n := range []int{1, 2, 7} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			r, q, _ := newReviewRuntimeFixture(t)
			release, e := r.o.Pool.Acquire(context.Background())
			must(t, e)
			defer release()
			cfg := *q.ConfigOverride
			agent := cfg.Agents[0]
			cfg.Agents = make([]AgentConfig, n)
			for i := range cfg.Agents {
				cfg.Agents[i] = agent
				cfg.Agents[i].Name = fmt.Sprintf("reviewer-%d", i)
			}
			cfg.Mode = ParseMode("fan_out")
			q.ConfigOverride = &cfg
			first := true
			calls := 0
			laterDispatches := 0
			r.beforePrompt = func(index uint64) {
				calls++
				if index > 0 {
					laterDispatches++
				}
				if first {
					first = false
					for i := 0; i < n; i++ {
						if !r.agentRegistered(q.ReviewID, uint64(i)) {
							t.Errorf("flag %d absent before first dispatch", i)
						}
					}
					must(t, r.Cancel(context.Background(), q.ReviewID))
				}
			}
			must(t, r.RunReview(context.Background(), q))
			if laterDispatches != n-1 {
				t.Fatal("source stagger count", laterDispatches, n-1)
			}
			if calls != n {
				t.Fatal("source staged dispatch plan changed", calls, n)
			}
			must(t, r.Close(context.Background()))
			if r.o.Manager.LiveCount() != 0 {
				t.Fatal("canceled registered review launched agent")
			}
		})
	}
}
