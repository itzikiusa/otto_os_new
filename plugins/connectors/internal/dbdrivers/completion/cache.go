package completion

import (
	"context"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"sync"
	"time"
)

const (
	TTL         = 300 * time.Second
	NegativeTTL = 20 * time.Second
)

type cacheKey struct {
	kind                         uint8
	connection, database, object string
}
type cached struct {
	value any
	built time.Time
	ttl   time.Duration
}
type Cache struct {
	mu       sync.Mutex
	ttl      time.Duration
	capacity int
	now      func() time.Time
	entries  map[cacheKey]cached
	building map[cacheKey]chan struct{}
}

func NewCache() *Cache { return NewCacheWithTTL(TTL) }
func NewCacheWithTTL(ttl time.Duration, capacity ...int) *Cache {
	cap := 0
	if len(capacity) > 0 {
		cap = max(1, capacity[0])
	}
	return &Cache{ttl: ttl, capacity: cap, now: time.Now, entries: map[cacheKey]cached{}, building: map[cacheKey]chan struct{}{}}
}
func cloneFields(fields []model.FieldSnap) []model.FieldSnap {
	out := make([]model.FieldSnap, len(fields))
	copy(out, fields)
	for i := range out {
		if out[i].Type != nil {
			s := *out[i].Type
			out[i].Type = &s
		}
	}
	return out
}
func cloneSnapshot(s *model.SchemaSnapshot) *model.SchemaSnapshot {
	if s == nil {
		return nil
	}
	v := *s
	v.Databases = append([]string{}, s.Databases...)
	v.Routines = append([]model.RoutineSnap{}, s.Routines...)
	v.Objects = make([]model.ObjectSnap, len(s.Objects))
	for i, o := range s.Objects {
		v.Objects[i] = o
		v.Objects[i].Fields = cloneFields(o.Fields)
	}
	return &v
}
func cloneCached(value any) any {
	switch v := value.(type) {
	case *model.SchemaSnapshot:
		return cloneSnapshot(v)
	case []model.FieldSnap:
		return cloneFields(v)
	case *string:
		if v == nil {
			return (*string)(nil)
		}
		s := *v
		return &s
	}
	return value
}
func (c *Cache) getLocked(key cacheKey) (any, bool) {
	v, ok := c.entries[key]
	if !ok || c.now().Sub(v.built) >= v.ttl {
		return nil, false
	}
	return cloneCached(v.value), true
}
func (c *Cache) get(key cacheKey) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.getLocked(key)
}
func (c *Cache) putLocked(key cacheKey, value any, ttl time.Duration) {
	if c.capacity > 0 && key.kind != 2 {
		for k, v := range c.entries {
			if k.kind == key.kind && c.now().Sub(v.built) >= v.ttl {
				delete(c.entries, k)
			}
		}
		if _, ok := c.entries[key]; !ok {
			for {
				count := 0
				var oldest cacheKey
				var at time.Time
				for k, v := range c.entries {
					if k.kind != key.kind {
						continue
					}
					count++
					if at.IsZero() || v.built.Before(at) {
						oldest, at = k, v.built
					}
				}
				if count < c.capacity {
					break
				}
				delete(c.entries, oldest)
			}
		}
	}
	c.entries[key] = cached{cloneCached(value), c.now(), ttl}
}
func (c *Cache) getOrBuild(ctx context.Context, key cacheKey, build func(context.Context) (any, time.Duration, error)) (any, error) {
	for {
		c.mu.Lock()
		if v, ok := c.getLocked(key); ok {
			c.mu.Unlock()
			return v, nil
		}
		if waiting, ok := c.building[key]; ok {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-waiting:
				continue
			}
		}
		done := make(chan struct{})
		c.building[key] = done
		c.mu.Unlock()
		return func() (any, error) {
			defer func() {
				c.mu.Lock()
				delete(c.building, key)
				close(done)
				c.mu.Unlock()
			}()
			v, ttl, err := build(ctx)
			c.mu.Lock()
			if err == nil {
				c.putLocked(key, v, ttl)
			}
			c.mu.Unlock()
			if err != nil {
				return nil, err
			}
			return cloneCached(v), nil
		}()
	}
}
func (c *Cache) GetSnapshot(key, db string) *model.SchemaSnapshot {
	v, ok := c.get(cacheKey{kind: 0, connection: key, database: db})
	if !ok {
		return nil
	}
	return v.(*model.SchemaSnapshot)
}
func (c *Cache) PutSnapshot(key, db string, snap model.SchemaSnapshot) *model.SchemaSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(cacheKey{kind: 0, connection: key, database: db}, &snap, c.ttl)
	return cloneSnapshot(&snap)
}
func (c *Cache) SnapshotOrBuild(ctx context.Context, key, db string, build func(context.Context) (*model.SchemaSnapshot, error)) (*model.SchemaSnapshot, error) {
	v, e := c.getOrBuild(ctx, cacheKey{kind: 0, connection: key, database: db}, func(ctx context.Context) (any, time.Duration, error) {
		snap, err := build(ctx)
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		if err != nil || snap == nil {
			return &model.SchemaSnapshot{}, NegativeTTL, nil
		}
		return snap, c.ttl, nil
	})
	if e != nil {
		return nil, e
	}
	return v.(*model.SchemaSnapshot), nil
}
func (c *Cache) GetFields(key, db, object string) []model.FieldSnap {
	v, ok := c.get(cacheKey{kind: 1, connection: key, database: db, object: object})
	if !ok {
		return nil
	}
	return v.([]model.FieldSnap)
}
func (c *Cache) PutFields(key, db, object string, fields []model.FieldSnap) []model.FieldSnap {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(cacheKey{kind: 1, connection: key, database: db, object: object}, fields, c.ttl)
	return cloneFields(fields)
}
func (c *Cache) FieldsOrBuild(ctx context.Context, key, db, object string, build func(context.Context) ([]model.FieldSnap, error)) ([]model.FieldSnap, error) {
	v, e := c.getOrBuild(ctx, cacheKey{kind: 1, connection: key, database: db, object: object}, func(ctx context.Context) (any, time.Duration, error) {
		fields, err := build(ctx)
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		if err != nil || len(fields) == 0 {
			return []model.FieldSnap{}, NegativeTTL, nil
		}
		return fields, c.ttl, nil
	})
	if e != nil {
		return nil, e
	}
	return v.([]model.FieldSnap), nil
}
func (c *Cache) GetFirstDB(key string) (*string, bool) {
	v, ok := c.get(cacheKey{kind: 2, connection: key})
	if !ok {
		return nil, false
	}
	return v.(*string), true
}
func (c *Cache) PutFirstDB(key string, db *string) {
	ttl := TTL
	if db == nil {
		ttl = NegativeTTL
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(cacheKey{kind: 2, connection: key}, db, ttl)
}

// Invalidate matches source: remove ready values only; an already-running
// builder may publish afterward. Delivery authorization remains caller-owned.
func (c *Cache) Invalidate(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if k.connection == key {
			delete(c.entries, k)
		}
	}
}
func (c *Cache) Sweep() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	dropped := 0
	for k, v := range c.entries {
		if c.now().Sub(v.built) >= v.ttl {
			delete(c.entries, k)
			dropped++
		}
	}
	return dropped
}
func (c *Cache) SnapshotCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for k := range c.entries {
		if k.kind == 0 {
			n++
		}
	}
	return n
}
