package runwithotto

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceRunEngineClaimsCancelAndBoundedIdleWait(t *testing.T) {
	engine := NewEngine(context.Background())
	var wins atomic.Int32
	var workers sync.WaitGroup
	release := make(chan struct{})
	attempted := make(chan struct{}, 32)
	for i := 0; i < 32; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			ctx, done, ok := engine.claim("run")
			if !ok {
				attempted <- struct{}{}
				return
			}
			wins.Add(1)
			attempted <- struct{}{}
			<-release
			select {
			case <-ctx.Done():
			default:
				t.Error("source cancel did not reach actual claim context")
			}
			done()
		}()
	}
	for i := 0; i < 32; i++ {
		<-attempted
	}
	if wins.Load() != 1 || !engine.IsInflight("run") {
		t.Fatal("duplicate engine admission", wins.Load())
	}
	if engine.WaitIdle(context.Background(), "run", time.Millisecond) {
		t.Fatal("active claim reported idle")
	}
	engine.Cancel("run")
	close(release)
	workers.Wait()
	if !engine.WaitIdle(context.Background(), "run", time.Second) || engine.IsInflight("run") {
		t.Fatal("claim not retired")
	}
	ctx, done, ok := engine.claim("run")
	if !ok || ctx.Err() != nil {
		t.Fatal("retired token poisoned next claim", ok, ctx.Err())
	}
	done()
	done()
	engine.Cancel("absent")
	if !engine.WaitIdle(context.Background(), "absent", time.Millisecond) {
		t.Fatal("unclaimed run blocked")
	}
}
