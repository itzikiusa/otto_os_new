package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/core"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Original source: crates/otto-aws/src/regions.rs::parses_and_sorts_regions; source case SHA256 96dc67e22adfcd4860f9ef14e683637da9dd529f55449ba034204e7eda89c269.
func TestOriginalAWSCase066(t *testing.T) {
	v := originalAWSJSON(t, `{"Regions":[{"RegionName":"us-east-1"},{"RegionName":"eu-west-1"},{"Endpoint":"x"}]}`)

	// source-assert: 1
	if !reflect.DeepEqual(ParseRegions(v), []string{"eu-west-1", "us-east-1"}) {
		t.Fatal("sorted region codes")
	}

	// source-assert: 2
	if !IsAllRegions(ptr("all")) {
		t.Fatal("all-regions selector")
	}

	// source-assert: 3
	if IsAllRegions(ptr("eu-west-1")) {
		t.Fatal("single region misclassified")
	}

	// source-assert: 4
	if IsAllRegions(nil) {
		t.Fatal("absent region misclassified")
	}

}

// Original source: crates/otto-aws/src/regions.rs::fan_out_is_bounded_and_keeps_partial_failures; source case SHA256 9ca7488a4419d92b28724220359b16fdefb4074c57cddbd5f98f997be8e1fb60.
func TestOriginalAWSCase067(t *testing.T) {
	regions := []string{}
	for i := 0; i < 20; i++ {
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
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 1
	if len(ok) != 19 {
		t.Fatal("partial successes")
	}

	// source-assert: 2
	if ok[0].Region != "r-0" {
		t.Fatal("input order")
	}

	// source-assert: 3
	if !reflect.DeepEqual(errs, []RegionError{{Region: "r-3", Message: "not authorized in r-3"}}) {
		t.Fatal("regional error shape")
	}

	// source-assert: 4
	if peak.Load() > 6 {
		t.Fatal("fanout limit")
	}

}

// Original source: crates/otto-aws/src/regions.rs::dropping_a_fan_out_cancels_in_flight_calls; source case SHA256 1b759e791643bffe24cee846ea81eead90536e92827259580521ebc3c8d3c56e.
func TestOriginalAWSCase068(t *testing.T) {
	regions := []string{}
	for i := 0; i < 17; i++ {
		regions = append(regions, fmt.Sprintf("r-%d", i))
	}
	var started, dropped, finished atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _, _ = FanOut(ctx, regions, func(ctx context.Context, r string) (int, error) {
		started.Add(1)
		defer dropped.Add(1)
		select {
		case <-time.After(30 * time.Second):
			finished.Add(1)
			return 0, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	})
	time.Sleep(20 * time.Millisecond)

	// source-assert: 1
	if started.Load() != 6 {
		t.Fatal("started callback bound")
	}

	// source-assert: 2
	if dropped.Load() != 6 {
		t.Fatal("in-flight callbacks not joined")
	}

	// source-assert: 3
	if finished.Load() != 0 {
		t.Fatal("cancelled callback completed work")
	}

}

// Original source: crates/otto-aws/src/regions.rs::cached_all_dedupes_concurrent_and_repeat_calls; source case SHA256 e7bd4025306f8ecedf0219fa9181a7f240789b03bd1982fc732e24a4d931a14e.
func TestOriginalAWSCase069(t *testing.T) {
	cache := NewRegionCache()
	ctx := context.Background()
	var computes atomic.Int32
	key := AllRegionKey("acct-cache-test", "ec2", []any{"q", 1})
	run := func() (any, error) {
		return cache.CachedAll(ctx, key, func(context.Context) (any, error) {
			computes.Add(1)
			time.Sleep(30 * time.Millisecond)
			return map[string]any{"instances": []any{}}, nil
		})
	}
	var wg sync.WaitGroup
	var failures atomic.Int32
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := run(); e != nil {
				failures.Add(1)
			}
		}()
	}
	wg.Wait()

	// source-assert: 1
	if failures.Load() != 0 {
		t.Fatal("concurrent callers failed")
	}

	// source-assert: 2
	if computes.Load() != 1 {
		t.Fatal("single flight count")
	}
	if _, e := run(); e != nil {
		t.Fatal(e)
	}

	// source-assert: 3
	if computes.Load() != 1 {
		t.Fatal("repeat cache miss")
	}
	cache.Invalidate("acct-cache-test")
	if _, e := run(); e != nil {
		t.Fatal(e)
	}

	// source-assert: 4
	if computes.Load() != 2 {
		t.Fatal("invalidation did not refetch")
	}
	k2 := AllRegionKey("acct-cache-err", "ec2", nil)
	_, e := cache.CachedAll(ctx, k2, func(context.Context) (any, error) { return nil, core.Error{Kind: core.Upstream, Detail: "boom"} })

	// source-assert: 5
	if e == nil {
		t.Fatal("error hidden")
	}
	ok, e := cache.CachedAll(ctx, k2, func(context.Context) (any, error) { return 1, nil })
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 6
	if ok != json.Number("1") {
		t.Fatal("error cached or replacement value lost")
	}

}

// Original source: crates/otto-aws/src/regions.rs::all_regions_login_required_surfaces_the_sign_in_error; source case SHA256 f25b32ba88f2a5b7f23a71ff58e228c98eb9f0ae6ea658f7f47ce5ba7404980a.
func TestOriginalAWSCase070(t *testing.T) {
	_, _, e := FanOut(context.Background(), []string{"a", "b"}, func(context.Context, string) (int, error) {
		return 0, core.Error{Kind: core.Invalid, Detail: "login required: token expired"}
	})
	var typed core.Error

	// source-assert: 1
	if !errors.As(e, &typed) || typed.Kind != core.Invalid || !strings.HasPrefix(typed.Detail, "login required") {
		t.Fatal("sign-in error hidden")
	}

}
