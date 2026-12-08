package completion

import (
	"context"
	"errors"
	"otto/internal/dbdrivers/model"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCacheSingleFlightNegativeTTLAndOwnership(t *testing.T) {
	now := time.Unix(1, 0)
	cache := NewCacheWithTTL(time.Minute, 2)
	cache.now = func() time.Time { return now }
	var builds atomic.Int32
	start := make(chan struct{})
	done := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := cache.SnapshotOrBuild(context.Background(), "k", "db", func(context.Context) (*model.SchemaSnapshot, error) {
				if builds.Add(1) == 1 {
					close(start)
				}
				<-done
				return &model.SchemaSnapshot{Databases: []string{"db"}}, nil
			})
			if e != nil {
				t.Error(e)
			}
		}()
	}
	<-start
	close(done)
	wg.Wait()
	if builds.Load() != 1 {
		t.Fatal(builds.Load())
	}
	s := cache.GetSnapshot("k", "db")
	s.Databases[0] = "mutated"
	if cache.GetSnapshot("k", "db").Databases[0] != "db" {
		t.Fatal("cache ownership leak")
	}
	cache.Invalidate("k")
	if cache.GetSnapshot("k", "db") != nil {
		t.Fatal("invalidate")
	}
	bad := func(context.Context) (*model.SchemaSnapshot, error) {
		builds.Add(1)
		return nil, errors.New("fixture unavailable")
	}
	_, _ = cache.SnapshotOrBuild(context.Background(), "k", "db", bad)
	_, _ = cache.SnapshotOrBuild(context.Background(), "k", "db", bad)
	if builds.Load() != 2 {
		t.Fatal("no negative cache", builds.Load())
	}
	now = now.Add(21 * time.Second)
	_, _ = cache.SnapshotOrBuild(context.Background(), "k", "db", bad)
	if builds.Load() != 3 {
		t.Fatal("negative TTL")
	}
}
func TestCacheFieldsFirstDBSweepAndCapacity(t *testing.T) {
	now := time.Unix(1, 0)
	cache := NewCacheWithTTL(time.Minute, 1)
	cache.now = func() time.Time { return now }
	cache.PutSnapshot("a", "db", model.SchemaSnapshot{})
	now = now.Add(time.Second)
	cache.PutSnapshot("b", "db", model.SchemaSnapshot{})
	if cache.GetSnapshot("a", "db") != nil || cache.SnapshotCount() != 1 {
		t.Fatal("capacity")
	}
	cache.PutFirstDB("a", nil)
	db, ok := cache.GetFirstDB("a")
	if !ok || db != nil {
		t.Fatal(db, ok)
	}
	fields, e := cache.FieldsOrBuild(context.Background(), "a", "db", "c", func(context.Context) ([]model.FieldSnap, error) { return []model.FieldSnap{{Name: "id"}}, nil })
	if e != nil || fields[0].Name != "id" {
		t.Fatal(fields, e)
	}
	now = now.Add(61 * time.Second)
	if cache.Sweep() != 3 {
		t.Fatal("expiry sweep")
	}
}

func TestCacheBuildPanicReleasesGateAndBookkeeping(t *testing.T) {
	c := NewCache()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic hidden")
			}
		}()
		_, _ = c.SnapshotOrBuild(context.Background(), "k", "db", func(context.Context) (*model.SchemaSnapshot, error) { panic("fixture") })
	}()
	s, e := c.SnapshotOrBuild(context.Background(), "k", "db", func(context.Context) (*model.SchemaSnapshot, error) {
		return &model.SchemaSnapshot{Databases: []string{"db"}}, nil
	})
	if e != nil || len(s.Databases) != 1 {
		t.Fatal(s, e)
	}
	c.Invalidate("never-built")
	if len(c.building) != 0 {
		t.Fatal("unbounded flight bookkeeping")
	}
}
func TestCacheInvalidationKeepsSourceReadyOnlySemantics(t *testing.T) {
	c := NewCache()
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, e := c.SnapshotOrBuild(context.Background(), "k", "db", func(context.Context) (*model.SchemaSnapshot, error) {
			close(started)
			<-release
			return &model.SchemaSnapshot{}, nil
		})
		done <- e
	}()
	<-started
	c.Invalidate("k")
	close(release)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if c.GetSnapshot("k", "db") == nil {
		t.Fatal("source ready-only invalidation must allow an already-running build to publish")
	}
	if len(c.building) != 0 {
		t.Fatal("retained build bookkeeping")
	}
}
