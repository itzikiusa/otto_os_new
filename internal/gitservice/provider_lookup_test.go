package gitservice

import (
	"testing"
	"time"
)

func TestProviderLookupCacheBoundsAndExpiration(t *testing.T) {
	cache := newProviderLookupCache()
	cache.maxBytes = 8
	cache.maxEntry = 4
	cache.maxEntries = 2
	cache.put("one", "1234")
	cache.put("two", "5678")
	cache.put("large", "12345")
	cache.put("three", "abcd")
	if _, ok := cache.get("one"); ok {
		t.Fatal("oldest entry retained")
	}
	if cache.bytes != 8 {
		t.Fatal(cache.bytes)
	}
	cache.mu.Lock()
	entry := cache.entries["two"]
	entry.at = entry.at.Add(-11 * time.Minute)
	cache.entries["two"] = entry
	cache.mu.Unlock()
	if _, ok := cache.get("two"); ok {
		t.Fatal("expired lookup retained")
	}
}
