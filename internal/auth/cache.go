package auth

import (
	"sync"
	"time"
	"weak"
)

const CacheTTL = 10 * time.Second
const CacheCapacity = 4096
const maxInvalidations = 128

// GrantsInvalidator is the state-grant cache boundary. The auth repository
// never performs feature/workspace grant checks while resolving a bearer.
type GrantsInvalidator interface{ InvalidateUser(string) }
type cacheEntry struct {
	ctx Context
	at  time.Time
}
type invalidation struct {
	generation uint64
	user       bool
	key        string
}
type Cache struct {
	mu           sync.Mutex
	entries      map[string]cacheEntry
	byUser       map[string]map[string]struct{}
	generation   uint64
	history      []invalidation
	enabled      bool
	grants       GrantsInvalidator
	registration uint64
}

var cacheRegistry = struct {
	sync.Mutex
	next   uint64
	caches map[uint64]weak.Pointer[Cache]
}{caches: make(map[uint64]weak.Pointer[Cache])}

func NewCache(enabled bool) *Cache {
	c := &Cache{entries: make(map[string]cacheEntry), byUser: make(map[string]map[string]struct{}), enabled: enabled}
	cacheRegistry.Lock()
	defer cacheRegistry.Unlock()
	for k, v := range cacheRegistry.caches {
		if v.Value() == nil {
			delete(cacheRegistry.caches, k)
		}
	}
	cacheRegistry.next++
	c.registration = cacheRegistry.next
	cacheRegistry.caches[c.registration] = weak.Make(c)
	return c
}
func (c *Cache) Close() {
	cacheRegistry.Lock()
	delete(cacheRegistry.caches, c.registration)
	cacheRegistry.Unlock()
}
func (c *Cache) SetGrantInvalidator(g GrantsInvalidator) { c.mu.Lock(); c.grants = g; c.mu.Unlock() }
func liveCaches() []*Cache {
	cacheRegistry.Lock()
	defer cacheRegistry.Unlock()
	out := make([]*Cache, 0, len(cacheRegistry.caches))
	for k, v := range cacheRegistry.caches {
		if c := v.Value(); c != nil {
			out = append(out, c)
		} else {
			delete(cacheRegistry.caches, k)
		}
	}
	return out
}
func EvictEverywhere(hash string) {
	for _, c := range liveCaches() {
		c.Evict(hash)
	}
}

// As in the source process registry, this evicts auth entries only. Direct
// Cache.EvictUser additionally invalidates the attached state-grant cache.
func EvictUserEverywhere(user string) {
	for _, c := range liveCaches() {
		c.mu.Lock()
		c.record(true, user)
		c.evictUserLocked(user)
		c.mu.Unlock()
	}
}
func cloneString(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func cloneScope(s MCPScope) MCPScope {
	s.WorkspaceID = cloneString(s.WorkspaceID)
	if s.Tools != nil {
		v := make([]string, len(*s.Tools))
		copy(v, *s.Tools)
		s.Tools = &v
	}
	return s
}
func cloneContext(c Context) Context {
	if c.Scope != nil {
		v := *c.Scope
		c.Scope = &v
	}
	if c.MCPScope != nil {
		v := cloneScope(*c.MCPScope)
		c.MCPScope = &v
	}
	c.MCPSessionID = cloneString(c.MCPSessionID)
	c.ManagedSessionID = cloneString(c.ManagedSessionID)
	return c
}
func (c *Cache) Get(hash string) *Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return nil
	}
	v, ok := c.entries[hash]
	if !ok {
		return nil
	}
	if time.Since(v.at) > CacheTTL {
		delete(c.entries, hash)
		c.scrubHash(hash)
		return nil
	}
	out := cloneContext(v.ctx)
	return &out
}
func (c *Cache) Generation() uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.generation }
func (c *Cache) InsertIfCurrent(started uint64, hash, user string, ctx Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return
	}
	if started != c.generation {
		if started > c.generation || len(c.history) == 0 || c.history[0].generation > started+1 {
			return
		}
		for _, v := range c.history {
			if v.generation > started && (v.user && v.key == user || !v.user && v.key == hash) {
				return
			}
		}
	}
	if _, ok := c.entries[hash]; !ok && len(c.entries) >= CacheCapacity {
		for h, v := range c.entries {
			if time.Since(v.at) > CacheTTL {
				delete(c.entries, h)
			}
		}
		for u, hashes := range c.byUser {
			for h := range hashes {
				if _, ok := c.entries[h]; !ok {
					delete(hashes, h)
				}
			}
			if len(hashes) == 0 {
				delete(c.byUser, u)
			}
		}
		if len(c.entries) >= CacheCapacity {
			clear(c.entries)
			clear(c.byUser)
		}
	}
	c.entries[hash] = cacheEntry{cloneContext(ctx), time.Now()}
	if c.byUser[user] == nil {
		c.byUser[user] = make(map[string]struct{})
	}
	c.byUser[user][hash] = struct{}{}
}
func (c *Cache) record(user bool, key string) {
	c.generation++
	c.history = append(c.history, invalidation{c.generation, user, key})
	if len(c.history) > maxInvalidations {
		copy(c.history, c.history[1:])
		c.history = c.history[:maxInvalidations]
	}
}
func (c *Cache) scrubHash(hash string) {
	for u, hashes := range c.byUser {
		delete(hashes, hash)
		if len(hashes) == 0 {
			delete(c.byUser, u)
		}
	}
}
func (c *Cache) Evict(hash string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.record(false, hash)
	delete(c.entries, hash)
	c.scrubHash(hash)
}
func (c *Cache) evictUserLocked(user string) {
	for h := range c.byUser[user] {
		delete(c.entries, h)
	}
	delete(c.byUser, user)
}
func (c *Cache) EvictUser(user string) {
	c.mu.Lock()
	g := c.grants
	c.record(true, user)
	c.evictUserLocked(user)
	c.mu.Unlock()
	if g != nil {
		g.InvalidateUser(user)
	}
}
func (c *Cache) InvalidateUser(user string) { c.EvictUser(user) }

type NoopGrantsInvalidator struct{}

func (NoopGrantsInvalidator) InvalidateUser(string) {}
