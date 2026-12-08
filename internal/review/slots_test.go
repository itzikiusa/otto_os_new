package review

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSourceSpawnedReviewersNeverExceedCap(t *testing.T) {
	pool := NewReviewerPool(3)
	var live, peak atomic.Int32
	entered := make(chan struct{}, 12)
	release := make(chan struct{})
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			done, e := pool.Acquire(context.Background())
			if e != nil {
				t.Error(e)
				return
			}
			defer done()
			n := live.Add(1)
			for {
				old := peak.Load()
				if old >= n || peak.CompareAndSwap(old, n) {
					break
				}
			}
			entered <- struct{}{}
			<-release
			live.Add(-1)
		}()
	}
	for range 3 {
		<-entered
	}
	select {
	case <-entered:
		t.Fatal("fourth reviewer ran")
	default:
	}
	close(release)
	wg.Wait()
	if peak.Load() != 3 {
		t.Fatal(peak.Load())
	}
	if ReviewerSlots() == nil {
		t.Fatal("process pool missing")
	}
}
func TestReviewerSlotsCanceledWaitDoesNotLeakAndReleaseIdempotent(t *testing.T) {
	p := NewReviewerPool(1)
	release, e := p.Acquire(context.Background())
	must(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if done, e := p.Acquire(ctx); e == nil || done != nil {
		t.Fatal(done != nil, e)
	}
	release()
	release()
	done, e := p.Acquire(context.Background())
	must(t, e)
	done()
}
func TestSourceFallbackEmptyRankAndLocationStable(t *testing.T) {
	if DeterministicSummary(nil) != "[]" || DeterministicSummary([][]Finding{{}, {}}) != "[]" {
		t.Fatal("empty")
	}
	f := func(p string, l uint32, s, b string) Finding {
		return Finding{Path: &p, Line: &l, Severity: s, Body: b}
	}
	batch := [][]Finding{{f("z.rs", 5, "info", "note z"), f("b.rs", 40, "warn", "warn b"), f("a.rs", 9, "warn", "agreed warn")}, {f("a.rs", 9, "warn", "agreed warn"), f("c.rs", 1, "bug", "the bug")}}
	a := ParseDraftComments("r", DeterministicSummary(batch))
	if len(a) != 4 {
		t.Fatal(a)
	}
	for i, b := range []string{"the bug", "agreed warn", "warn b", "note z"} {
		if a[i].Body != b {
			t.Fatal(a)
		}
	}
	if DeterministicSummary(batch) != DeterministicSummary(batch) {
		t.Fatal("unstable")
	}
}
