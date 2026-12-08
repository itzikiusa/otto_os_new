package mysql

import (
	"context"
	"testing"
)

func TestPoolIdleEvictionReleasesOnlyCacheOwnership(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil)
	cfg := fixtureConfig(f)
	ctx := context.Background()
	p := newPoolManager()
	old, e := p.lease(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	if n := p.evictIdle(0); n != 1 {
		t.Fatal(n)
	}
	if _, e = old.DB.ExecContext(ctx, "SET @held_fixture=1"); e != nil {
		t.Fatal("idle eviction closed an in-flight captured pool", e)
	}
	fresh, e := p.lease(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	if old.DB == fresh.DB {
		t.Fatal("idle generation was reused")
	}
	old.Close()
	if e = old.DB.PingContext(ctx); e == nil {
		t.Fatal("last detached owner did not close idle pool")
	}
	fresh.Close()
	p.Close(ctx, cfg.CacheKey())
}
func TestDetachedPoolCloseCannotCloseFutureGeneration(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil)
	cfg := fixtureConfig(f)
	ctx := context.Background()
	p := newPoolManager()
	old, e := p.lease(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	old.Close()
	captured := p.detach(cfg.CacheKey())
	fresh, e := p.lease(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer fresh.Close()
	defer p.Close(ctx, cfg.CacheKey())
	captured.Close(ctx, cfg.CacheKey())
	if _, e = fresh.DB.ExecContext(ctx, "SET @future_fixture=1"); e != nil {
		t.Fatal("detached close targeted replacement pool", e)
	}
	if old.DB == fresh.DB {
		t.Fatal("detach reused captured generation")
	}
}
