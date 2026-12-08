package gitservice

import (
	"sync"
	"time"
)

type providerLookupEntry struct {
	body string
	at   time.Time
}
type providerLookupCache struct {
	mu                                    sync.Mutex
	entries                               map[string]providerLookupEntry
	bytes, maxBytes, maxEntry, maxEntries int
}

func newProviderLookupCache() *providerLookupCache {
	return &providerLookupCache{entries: map[string]providerLookupEntry{}, maxBytes: 4 << 20, maxEntry: 1 << 20, maxEntries: 128}
}
func (c *providerLookupCache) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return "", false
	}
	if time.Since(entry.at) >= 10*time.Minute {
		delete(c.entries, key)
		c.bytes -= len(entry.body)
		return "", false
	}
	return entry.body, true
}
func (c *providerLookupCache) put(key, body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(body) > c.maxEntry || len(body) > c.maxBytes {
		return
	}
	if old, ok := c.entries[key]; ok {
		delete(c.entries, key)
		c.bytes -= len(old.body)
	}
	for len(c.entries) > 0 && (c.bytes+len(body) > c.maxBytes || len(c.entries) >= c.maxEntries) {
		oldest := ""
		var at time.Time
		for key, entry := range c.entries {
			if oldest == "" || entry.at.Before(at) {
				oldest, at = key, entry.at
			}
		}
		c.bytes -= len(c.entries[oldest].body)
		delete(c.entries, oldest)
	}
	c.entries[key] = providerLookupEntry{body, time.Now()}
	c.bytes += len(body)
}
