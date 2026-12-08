package mission

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/keyedlocks"
	"otto/internal/orderedjson"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Source mission.rs concurrent_misses_share_one_build: all eight tasks and the
// original 50ms builder delay remain; another workspace must build independently.
func TestSourceConcurrentMissesShareOneBuild(t *testing.T) {
	s := &Service{cache: map[string]cacheEntry{}, building: keyedlocks.New[string]()}
	var builds atomic.Int32
	build := func() View { builds.Add(1); time.Sleep(50 * time.Millisecond); return empty() }
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := s.singleFlight(context.Background(), "ws", build); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if n := builds.Load(); n != 1 {
		t.Fatal(n)
	}
	if _, e := s.singleFlight(context.Background(), "other", build); e != nil {
		t.Fatal(e)
	}
	if n := builds.Load(); n != 2 {
		t.Fatal(n)
	}
	if !s.building.IsEmpty() {
		t.Fatal("retained idle gates")
	}
}
func TestMissionCacheOwnsCopiesAndTTLStartsAfterBuild(t *testing.T) {
	s := &Service{cache: map[string]cacheEntry{}, building: keyedlocks.New[string]()}
	id := "session"
	cost := 1.0
	v, e := s.singleFlight(context.Background(), "ws", func() View {
		x := empty()
		x.Working = append(x.Working, Item{ID: id, SessionID: &id, CostUSD: &cost})
		return x
	})
	if e != nil {
		t.Fatal(e)
	}
	*v.Working[0].SessionID = "mutated"
	*v.Working[0].CostUSD = 2
	v.Working[0].ID = "wrong"
	cached, ok := s.cached("ws")
	if !ok || cached.Working[0].ID != "session" || *cached.Working[0].SessionID != "session" || *cached.Working[0].CostUSD != 1 {
		t.Fatal(cached, ok)
	}
	s.mu.Lock()
	old := s.cache["ws"]
	old.born = time.Now().Add(-3 * time.Second)
	s.cache["ws"] = old
	s.mu.Unlock()
	if _, ok = s.cached("ws"); ok {
		t.Fatal("3second boundary remained live")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = s.singleFlight(ctx, "ws", empty); e == nil {
		t.Fatal("canceled build admitted")
	}
}
func TestMissionWireSourceFloatOmissionAndChronoAge(t *testing.T) {
	cost := 1.0
	raw, e := orderedjson.Marshal(Item{Kind: "swarm_run", ID: "<x>", Title: "a\u2028b", Status: "error", CostUSD: &cost})
	if e != nil || string(raw) != `{"kind":"swarm_run","id":"<x>","title":"a`+"\u2028"+`b","status":"error","cost_usd":1.0,"age_secs":0}` {
		t.Fatal(string(raw), e)
	}
	now, _ := chronotime.ParseRFC3339("2026-10-25T00:00:00Z")
	future, _ := chronotime.ParseRFC3339("2026-10-25T00:00:01Z")
	if age(now, future) != 0 {
		t.Fatal("negative age")
	}
}
