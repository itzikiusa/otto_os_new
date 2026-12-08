package redis

import (
	"context"
	"reflect"
	"testing"
)

func TestServerVersionPopulatesOnColdCatalogAndSkipsWarmRoundTrip(t *testing.T) {
	cfg, peer := engineFixture(t)
	driver := testDriver(t)
	ctx := context.Background()
	defer driver.Close(ctx, cfg.CacheKey())

	if driver.CachedServerVersion(cfg) != nil {
		t.Fatal("version cached before first use")
	}
	if _, err := driver.SchemaRoot(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if version := driver.CachedServerVersion(cfg); version == nil || *version != "8.0.1" {
		t.Fatalf("schema did not cache Redis version: %v", version)
	}
	if _, err := driver.SchemaRoot(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	probe, err := driver.Test(ctx, cfg)
	if err != nil || !probe.OK || probe.ServerVersion == nil || *probe.ServerVersion != "8.0.1" {
		t.Fatalf("warm probe lost Redis version: %+v, %v", probe, err)
	}

	peer.mu.Lock()
	var got []string
	for _, parts := range peer.seen {
		if parts[0] == "INFO" {
			got = append(got, parts[1])
		}
	}
	peer.mu.Unlock()
	if want := []string{"keyspace", "server", "keyspace"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("INFO sections got %v, want %v", got, want)
	}
	driver.Close(ctx, cfg.CacheKey())
	if driver.CachedServerVersion(cfg) != nil {
		t.Fatal("close retained server version")
	}
}

func TestServerVersionRemainsOptionalWhenCatalogCredentialsCannotSeeIt(t *testing.T) {
	cfg, peer := engineFixtureWithOverride(t, func(cmd []string) (string, bool) {
		if cmd[0] == "INFO" && cmd[1] == "server" {
			return "-NOPERM fixture\r\n", true
		}
		return "", false
	})
	driver := testDriver(t)
	ctx := context.Background()
	defer driver.Close(ctx, cfg.CacheKey())

	roots, err := driver.SchemaRoot(ctx, cfg)
	if err != nil || len(roots) != 2 || driver.CachedServerVersion(cfg) != nil {
		t.Fatalf("failed optional server version prevented schema: %#v, %v", roots, err)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	var got []string
	for _, parts := range peer.seen {
		if parts[0] == "INFO" {
			got = append(got, parts[1])
		}
	}
	if want := []string{"keyspace", "server", "keyspace"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("INFO fallback got %v, want %v", got, want)
	}
}
