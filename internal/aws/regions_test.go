package aws

import (
	"context"
	"fmt"
	"os"
	"otto/internal/core"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceRegionFanOutBoundedOrderedAndCancellation(t *testing.T) {
	regions := []string{}
	for i := range 20 {
		regions = append(regions, fmt.Sprintf("r-%d", i))
	}
	var live, peak atomic.Int32
	ok, errs, e := FanOut(context.Background(), regions, func(ctx context.Context, r string) (int, error) {
		n := live.Add(1)
		defer live.Add(-1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		if r == "r-3" {
			return 0, core.Error{Kind: core.Forbidden, Detail: "not authorized in r-3"}
		}
		return len(r), nil
	})
	if e != nil || len(ok) != 19 || ok[0].Region != "r-0" || len(errs) != 1 || errs[0].Message != "not authorized in r-3" || peak.Load() > 6 {
		t.Fatal(ok, errs, e, peak.Load())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	var started, done atomic.Int32
	_, _, e = FanOut(ctx, regions, func(ctx context.Context, r string) (int, error) {
		started.Add(1)
		defer done.Add(1)
		<-ctx.Done()
		return 0, ctx.Err()
	})
	if e == nil || started.Load() != done.Load() || started.Load() > 6 {
		t.Fatal(e, started.Load(), done.Load())
	}
	_, _, e = FanOut(context.Background(), []string{"a", "b"}, func(ctx context.Context, r string) (int, error) {
		if r == "a" {
			return 0, invalid("login required: expired")
		}
		return 0, core.Error{Kind: core.Forbidden, Detail: "denied"}
	})
	if e == nil {
		t.Fatal("all-failure login hidden")
	}
}
func TestSourceRegionWholeAnswerSingleFlightAndInvalidation(t *testing.T) {
	cache := NewRegionCache()
	ctx := context.Background()
	var calls atomic.Int32
	key := AllRegionKey("a", "ec2", map[string]any{"q": "web"})
	compute := func(context.Context) (any, error) {
		calls.Add(1)
		time.Sleep(10 * time.Millisecond)
		return map[string]any{"instances": []any{}}, nil
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := cache.CachedAll(ctx, key, compute); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	cache.Invalidate("a")
	if _, e := cache.CachedAll(ctx, key, compute); e != nil || calls.Load() != 2 {
		t.Fatal(calls.Load(), e)
	}
	k := AllRegionKey("a", "errors", nil)
	if _, e := cache.CachedAll(ctx, k, func(context.Context) (any, error) { return nil, invalid("fail") }); e == nil {
		t.Fatal("error discarded")
	}
	if _, e := cache.CachedAll(ctx, k, compute); e != nil {
		t.Fatal(e)
	}
	v, _ := ParseStdout(`{"Regions":[{"RegionName":"us-east-1"},{"RegionName":"eu-west-1"},{"RegionName":"us-east-1"},{}]}`)
	if got := ParseRegions(v); len(got) != 2 || got[0] != "eu-west-1" {
		t.Fatal(got)
	}
}
func TestSourceEnabledRegionFailureFallsBackButExpiryStops(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	if e := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'AccessDenied' >&2\nexit 254\n"), 0700); e != nil {
		t.Fatal(e)
	}
	before := s.runner.Stats().SpawnedTotal
	for range 2 {
		v, e := s.EnabledRegions(ctx, row)
		if e != nil || len(v) != 1 || v[0] != row.Region {
			t.Fatal(v, e)
		}
	}
	if s.runner.Stats().SpawnedTotal != before+1 {
		t.Fatal("region ttl missed")
	}
	s.regions = NewRegionCache()
	if e := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'ExpiredToken' >&2\nexit 254\n"), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := s.EnabledRegions(ctx, row); e == nil {
		t.Fatal("expiry fallback")
	}
}
