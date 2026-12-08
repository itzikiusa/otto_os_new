package dbviewer

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/dbdrivers/model"
)

func TestGraphCacheSingleFlightCanceledWaiterAndTTL(t *testing.T) {
	cache := newGraphCache()
	clock := time.Unix(1, 0)
	cache.now = func() time.Time { return clock }
	entered, release := make(chan struct{}), make(chan struct{})
	var builds atomic.Int32
	factory := func(context.Context) (model.SchemaGraph, error) {
		builds.Add(1)
		close(entered)
		<-release
		return model.SchemaGraph{Schema: "app"}, nil
	}
	done := make(chan error, 1)
	go func() { _, e := cache.getOrBuild(context.Background(), "c\x00key", factory); done <- e }()
	awaitQuerySignal(t, entered)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := cache.getOrBuild(ctx, "c\x00key", factory); e != context.Canceled {
		t.Fatal(e)
	}
	close(release)
	mustOK(t, awaitQueryError(t, done))
	if builds.Load() != 1 {
		t.Fatal("canceled waiter started another build")
	}
	_, e := cache.getOrBuild(context.Background(), "c\x00key", func(context.Context) (model.SchemaGraph, error) {
		t.Fatal("warm cache rebuilt")
		return model.SchemaGraph{}, nil
	})
	mustOK(t, e)
	clock = clock.Add(120 * time.Second)
	if cache.sweep() != 1 || cache.get("c\x00key") != nil {
		t.Fatal("120 second boundary not expired")
	}
}
func TestGraphCacheFailureNotCachedAndSourceRefreshOnlyInvalidatesReadyGraphs(t *testing.T) {
	cache := newGraphCache()
	if _, e := cache.getOrBuild(context.Background(), "failed", func(context.Context) (model.SchemaGraph, error) {
		return model.SchemaGraph{}, errors.New("fixture failure")
	}); e == nil {
		t.Fatal("build failure hidden")
	}
	if cache.get("failed") != nil {
		t.Fatal("failure cached as success")
	}
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, e := cache.getOrBuild(context.Background(), "c\x00pending", func(context.Context) (model.SchemaGraph, error) {
			close(entered)
			<-release
			return model.SchemaGraph{Schema: "app"}, nil
		})
		done <- e
	}()
	awaitQuerySignal(t, entered)
	cache.invalidatePrefix("c\x00")
	close(release)
	mustOK(t, awaitQueryError(t, done))
	if cache.get("c\x00pending") == nil {
		t.Fatal("source refresh semantics changed: ready-only invalidation cancels pending publication")
	}
	cache.invalidatePrefix("c\x00")
	if cache.get("c\x00pending") != nil {
		t.Fatal("ready graph not invalidated")
	}
}
