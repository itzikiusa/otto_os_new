package completion

import (
	"context"
	"sync"
	"time"
)

type flightValue[V any] struct {
	value V
	built time.Time
	ttl   time.Duration
}

// SingleFlight caches independently scoped native schema samples. Builders set
// positive or negative TTLs explicitly. Mutable values need a constructor clone;
// absent one, callers must treat returned values as immutable.
type SingleFlight[K comparable, V any] struct {
	mu       sync.Mutex
	entries  map[K]flightValue[V]
	building map[K]chan struct{}
	now      func() time.Time
	clone    func(V) V
}

func NewSingleFlight[K comparable, V any](clone ...func(V) V) *SingleFlight[K, V] {
	c := &SingleFlight[K, V]{entries: map[K]flightValue[V]{}, building: map[K]chan struct{}{}, now: time.Now, clone: func(v V) V { return v }}
	if len(clone) > 0 && clone[0] != nil {
		c.clone = clone[0]
	}
	return c
}
func (c *SingleFlight[K, V]) getLocked(k K) (V, bool) {
	v, ok := c.entries[k]
	if !ok || c.now().Sub(v.built) >= v.ttl {
		var zero V
		return zero, false
	}
	return c.clone(v.value), true
}
func (c *SingleFlight[K, V]) Get(k K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.getLocked(k)
}
func (c *SingleFlight[K, V]) GetOrBuild(ctx context.Context, k K, build func(context.Context) (V, time.Duration, error)) (V, error) {
	for {
		if e := ctx.Err(); e != nil {
			var zero V
			return zero, e
		}
		c.mu.Lock()
		if v, ok := c.getLocked(k); ok {
			c.mu.Unlock()
			return v, nil
		}
		if gate, ok := c.building[k]; ok {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				var zero V
				return zero, ctx.Err()
			case <-gate:
				continue
			}
		}
		gate := make(chan struct{})
		c.building[k] = gate
		c.mu.Unlock()
		// Deferred cleanup also releases waiters when a native builder panics and a
		// surrounding HTTP recovery handler catches it.
		return func() (V, error) {
			defer func() { c.mu.Lock(); delete(c.building, k); close(gate); c.mu.Unlock() }()
			v, ttl, e := build(ctx)
			if e == nil {
				e = ctx.Err()
			}
			if e != nil {
				var zero V
				return zero, e
			}
			c.mu.Lock()
			{
				now := c.now()
				for key, entry := range c.entries {
					if now.Sub(entry.built) >= entry.ttl {
						delete(c.entries, key)
					}
				}
				c.entries[k] = flightValue[V]{c.clone(v), now, ttl}
			}
			c.mu.Unlock()
			return c.clone(v), nil
		}()
	}
}
func (c *SingleFlight[K, V]) Sweep() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for k, v := range c.entries {
		if c.now().Sub(v.built) >= v.ttl {
			delete(c.entries, k)
			n++
		}
	}
	return n
}

// InvalidateWhere drops ready entries only, matching source invalidate_where.
func (c *SingleFlight[K, V]) InvalidateWhere(pred func(K) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if pred(k) {
			delete(c.entries, k)
		}
	}
}
