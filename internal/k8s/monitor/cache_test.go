package monitor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestSourceDashboardCycleFleetAndClosedCache(t *testing.T) {
	now := time.Now()
	c := NewDashboardCache()
	c.now = func() time.Time { return now }
	original := map[string]any{"x": []any{"first"}}
	c.Put("cycle", "c1", original)
	original["x"].([]any)[0] = "changed"
	got, ok := c.Get("cycle", "c1")
	if !ok || got.(map[string]any)["x"].([]any)[0] != "first" {
		t.Fatal(got, ok)
	}
	got.(map[string]any)["x"].([]any)[0] = "caller"
	again, _ := c.Get("cycle", "c1")
	if again.(map[string]any)["x"].([]any)[0] != "first" {
		t.Fatal(again)
	}
	if _, ok = c.Get("cycle", "c2"); ok {
		t.Fatal("new cycle cached")
	}
	gen := c.Generation()
	c.PutFleet("fleet", gen, 2)
	c.BumpGeneration()
	if v, ok := c.GetFleet("fleet"); !ok || v != 2 {
		t.Fatal(v, ok)
	}
	now = now.Add(15 * time.Second)
	if _, ok = c.GetFleet("fleet"); ok {
		t.Fatal("floor boundary retained stale generation")
	}
	c.PutFleet("fleet", c.Generation(), 3)
	now = now.Add(16 * time.Second)
	if v, ok := c.GetFleet("fleet"); !ok || v != 3 {
		t.Fatal(v, ok)
	}
	c.PutClosed("sql", 4, time.Minute)
	if v, ok := c.GetClosed("sql"); !ok || v != 4 {
		t.Fatal(v, ok)
	}
	now = now.Add(time.Minute)
	if _, ok = c.GetClosed("sql"); ok {
		t.Fatal("closed boundary")
	}
	c.PutClosed("zero", 5, 0)
	if _, ok = c.GetClosed("zero"); ok {
		t.Fatal("zero ttl")
	}
	c.PutClosed("bounded", 6, 24*time.Hour)
	now = now.Add(time.Hour)
	if _, ok = c.GetClosed("bounded"); ok {
		t.Fatal("source 60 minute cap")
	}
	if _, ok = c.Get("cycle", "c1"); ok {
		t.Fatal("10minute safety age")
	}
}
func TestSourceDashboardCapacityClearsOnlyBeyond512(t *testing.T) {
	c := NewDashboardCache()
	for i := 0; i < 513; i++ {
		c.Put(fmt.Sprint(i), "c", i)
	}
	if _, ok := c.Get("0", "c"); !ok {
		t.Fatal("source permits 513 entries before next put")
	}
	c.Put("next", "c", 1)
	if _, ok := c.Get("0", "c"); ok {
		t.Fatal("source clear missing")
	}
	// Closed cache prunes expired entries before deciding to clear live ones.
	now := time.Now()
	c.now = func() time.Time { return now }
	for i := 0; i < 512; i++ {
		c.PutClosed(fmt.Sprint(i), i, 0)
	}
	c.PutClosed("live", 9, time.Minute)
	c.PutClosed("next", 10, time.Minute)
	if v, ok := c.GetClosed("live"); !ok || v != 9 {
		t.Fatal("live entry removed during expired pruning")
	}
}
func TestSourceDashboardSingleFlightCancellationAndIndependentKeys(t *testing.T) {
	c := NewDashboardCache()
	release, e := c.Flight(context.Background(), "same")
	if e != nil {
		t.Fatal(e)
	}
	other, e := c.Flight(context.Background(), "other")
	if e != nil {
		t.Fatal(e)
	}
	other()
	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	go func() {
		r, e := c.Flight(ctx, "same")
		if e == nil {
			r()
		}
		waiting <- e
	}()
	cancel()
	if e = <-waiting; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	count := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := c.Flight(context.Background(), "same")
			if e != nil {
				t.Error(e)
				return
			}
			defer r()
			if _, ok := c.Get("same", "cycle"); !ok {
				mu.Lock()
				count++
				mu.Unlock()
				c.Put("same", "cycle", true)
			}
		}()
	}
	release()
	release()
	wg.Wait()
	if count != 1 {
		t.Fatal("duplicate computation", count)
	}
	// Idle-flight pruning must not replace the lock still held by this caller.
	held, e := c.Flight(context.Background(), "held")
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 520; i++ {
		r, e := c.Flight(context.Background(), fmt.Sprint(i))
		if e != nil {
			t.Fatal(e)
		}
		r()
	}
	blocked, stop := context.WithCancel(context.Background())
	stop()
	if r, e := c.Flight(blocked, "held"); e == nil {
		r()
		t.Fatal("held flight replaced")
	}
	held()
}

func TestSourceDashboardCacheClonesNamedDigestAndStringArrays(t *testing.T) {
	c := NewDashboardCache()
	versions := []string{"v1"}
	original := HealthDigest{"drift": []any{map[string]any{"versions": versions}}}
	c.Put("digest", "cycle", original)
	versions[0] = "changed"
	original["new"] = "changed"
	raw, ok := c.Get("digest", "cycle")
	if !ok {
		t.Fatal("missing")
	}
	got := raw.(HealthDigest)
	if _, present := got["new"]; present {
		t.Fatal("named JSON map borrowed")
	}
	if v := got["drift"].([]any)[0].(map[string]any)["versions"].([]string)[0]; v != "v1" {
		t.Fatal(v)
	}
	got["drift"].([]any)[0].(map[string]any)["versions"].([]string)[0] = "caller"
	raw, _ = c.Get("digest", "cycle")
	if v := raw.(HealthDigest)["drift"].([]any)[0].(map[string]any)["versions"].([]string)[0]; v != "v1" {
		t.Fatal(v)
	}
}
