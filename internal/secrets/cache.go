package secrets

import (
	"sync"
	"time"
)

type cacheEntry struct {
	at    time.Time
	value string
	found bool
}
type Cache struct {
	inner      SecretStore
	ttl        time.Duration
	mu         sync.Mutex
	entries    map[string]cacheEntry
	generation uint64
}

func NewCache(s SecretStore, ttl time.Duration) *Cache {
	return &Cache{inner: s, ttl: ttl, entries: map[string]cacheEntry{}}
}
func (c *Cache) GetCached(k string) (string, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[k]
	if !ok || time.Since(e.at) >= c.ttl {
		return "", false, false
	}
	return e.value, e.found, true
}
func (c *Cache) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.entries) }
func (c *Cache) Get(k string) (string, bool, error) {
	if v, ok, cached := c.GetCached(k); cached {
		return v, ok, nil
	}
	c.mu.Lock()
	gen := c.generation
	c.mu.Unlock()
	v, ok, e := c.inner.Get(k)
	if e != nil {
		return "", false, e
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation == gen {
		if len(c.entries) >= 1024 {
			if _, has := c.entries[k]; !has {
				for k, e := range c.entries {
					if time.Since(e.at) >= c.ttl {
						delete(c.entries, k)
					}
				}
				if len(c.entries) >= 1024 {
					clear(c.entries)
				}
			}
		}
		c.entries[k] = cacheEntry{time.Now(), v, ok}
	}
	return v, ok, nil
}
func (c *Cache) evict(k string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	delete(c.entries, k)
}
func (c *Cache) Put(k, v string) error { c.evict(k); e := c.inner.Put(k, v); c.evict(k); return e }
func (c *Cache) Delete(k string) error { c.evict(k); e := c.inner.Delete(k); c.evict(k); return e }
