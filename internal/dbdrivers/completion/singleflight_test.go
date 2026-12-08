package completion

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGenericSingleFlightOwnershipExpiryAndInvalidation(t *testing.T) {
	c := NewSingleFlight[string, []string](func(v []string) []string { return append([]string{}, v...) })
	now := time.Unix(1, 0)
	c.now = func() time.Time { return now }
	var builds atomic.Int32
	build := func(context.Context) ([]string, time.Duration, error) {
		builds.Add(1)
		return []string{"field"}, time.Minute, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := c.GetOrBuild(context.Background(), "conn/db", build); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if builds.Load() != 1 {
		t.Fatal(builds.Load())
	}
	v, _ := c.Get("conn/db")
	v[0] = "mutated"
	v, _ = c.Get("conn/db")
	if v[0] != "field" {
		t.Fatal(v)
	}
	now = now.Add(time.Minute)
	if _, ok := c.Get("conn/db"); ok {
		t.Fatal("expired")
	}
	if c.Sweep() != 1 {
		t.Fatal("sweep")
	}
	_, _ = c.GetOrBuild(context.Background(), "conn/db", build)
	c.InvalidateWhere(func(k string) bool { return k == "conn/db" })
	if _, ok := c.Get("conn/db"); ok {
		t.Fatal("invalidate")
	}
}
func TestGenericSingleFlightCancellationPanicAndInvalidateDuringBuild(t *testing.T) {
	c := NewSingleFlight[string, int]()
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, e := c.GetOrBuild(context.Background(), "k", func(context.Context) (int, time.Duration, error) {
			close(started)
			<-release
			return 1, time.Minute, nil
		})
		done <- e
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := c.GetOrBuild(ctx, "k", func(context.Context) (int, time.Duration, error) { t.Error("waiter built"); return 0, 0, nil }); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	c.InvalidateWhere(func(k string) bool { return k == "k" })
	close(release)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if value, ok := c.Get("k"); !ok || value != 1 {
		t.Fatal("source ready-only invalidation must allow the in-flight build to publish", value, ok)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic hidden")
			}
		}()
		_, _ = c.GetOrBuild(context.Background(), "panic", func(context.Context) (int, time.Duration, error) { panic("fixture") })
	}()
	if v, e := c.GetOrBuild(context.Background(), "panic", func(context.Context) (int, time.Duration, error) { return 2, time.Minute, nil }); e != nil || v != 2 {
		t.Fatal(v, e)
	}
	if len(c.building) != 0 {
		t.Fatal("retained flight bookkeeping")
	}
}
