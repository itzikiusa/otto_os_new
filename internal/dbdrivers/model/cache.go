package model

import (
	"context"
	"sync"
	"time"
)

// CacheEntry captures only the detached generation. Owners close these values
// directly, never by looking the key up again after admitting a replacement.
type CacheEntry[T any] struct {
	Key   string
	Value T
}
type cacheSlot[T any] struct {
	gate     chan struct{}
	mu       sync.Mutex
	value    T
	ready    bool
	life     *Lifecycle
	refs     int
	lastUsed time.Time
}

func newSlot[T any]() *cacheSlot[T] {
	s := &cacheSlot[T]{gate: make(chan struct{}, 1), life: NewLifecycle(), lastUsed: time.Now()}
	s.gate <- struct{}{}
	return s
}

// ResourceCache serializes only initialization of the SAME key. The registry
// lock never surrounds native work. Initializers must honor the supplied
// context; discard closes a successfully-created but unpublished retired value.
type ResourceCache[T any] struct {
	mu      sync.Mutex
	slots   map[string]*cacheSlot[T]
	discard func(T)
}

func NewResourceCache[T any](discard func(T)) *ResourceCache[T] {
	return &ResourceCache[T]{discard: discard}
}
func (c *ResourceCache[T]) GetOrTryInit(ctx context.Context, key string, token *Lifecycle, usable func(T) bool, initializer func(context.Context) (T, error)) (T, error) {
	var zero T
	if e := token.Check(); e != nil {
		return zero, e
	}
	if e := ctx.Err(); e != nil {
		return zero, e
	}
	c.mu.Lock()
	if c.slots == nil {
		c.slots = map[string]*cacheSlot[T]{}
	}
	slot := c.slots[key]
	if slot == nil {
		slot = newSlot[T]()
		c.slots[key] = slot
	}
	slot.refs++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		slot.refs--
		slot.mu.Lock()
		ready := slot.ready
		slot.mu.Unlock()
		if slot.refs == 0 && !ready && c.slots[key] == slot {
			delete(c.slots, key)
		}
	}()
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-token.Done():
		return zero, token.Check()
	case <-slot.life.Done():
		return zero, slot.life.Check()
	case <-slot.gate:
	}
	defer func() { slot.gate <- struct{}{} }()
	if e := slot.life.Check(); e != nil {
		return zero, e
	}
	if e := token.Check(); e != nil {
		return zero, e
	}
	if e := ctx.Err(); e != nil {
		return zero, e
	}
	slot.mu.Lock()
	if slot.ready && (usable == nil || usable(slot.value)) {
		v := slot.value
		slot.lastUsed = time.Now()
		slot.mu.Unlock()
		return v, nil
	}
	slot.ready = false
	slot.value = zero
	slot.mu.Unlock()
	run, cancel := context.WithCancel(ctx)
	stopSlot := context.AfterFunc(slot.life.ctx, cancel)
	var stopToken func() bool
	if token != nil {
		token.init()
		stopToken = context.AfterFunc(token.ctx, cancel)
	}
	defer func() {
		stopSlot()
		if stopToken != nil {
			stopToken()
		}
		cancel()
	}()
	value, e := initializer(run)
	if e != nil {
		// Source's biased cancellation branch wins over a cooperative
		// initializer returning ctx.Err after generation retirement.
		if retired := slot.life.Check(); retired != nil {
			return zero, retired
		}
		if retired := token.Check(); retired != nil {
			return zero, retired
		}
		return zero, e
	}
	if e = slot.life.Check(); e == nil {
		e = token.Check()
	}
	if e == nil {
		e = ctx.Err()
	}
	if e != nil {
		if c.discard != nil {
			c.discard(value)
		}
		return zero, e
	}
	slot.mu.Lock()
	if e = slot.life.Check(); e == nil {
		e = token.Check()
	}
	if e != nil {
		slot.mu.Unlock()
		if c.discard != nil {
			c.discard(value)
		}
		return zero, e
	}
	slot.value = value
	slot.ready = true
	slot.lastUsed = time.Now()
	slot.mu.Unlock()
	return value, nil
}
func (c *ResourceCache[T]) GetReady(key string) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero T
	s := c.slots[key]
	if s == nil {
		return zero, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value, s.ready
}
func (c *ResourceCache[T]) InsertReady(key string, value T) {
	s := newSlot[T]()
	s.value = value
	s.ready = true
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.slots == nil {
		c.slots = map[string]*cacheSlot[T]{}
	}
	old := c.slots[key]
	c.slots[key] = s
	if old != nil {
		old.life.Retire()
	}
}
func (c *ResourceCache[T]) detach(keys []string) []CacheEntry[T] {
	out := []CacheEntry[T]{}
	for _, k := range keys {
		s := c.slots[k]
		if s == nil {
			continue
		}
		delete(c.slots, k)
		s.life.Retire()
		s.mu.Lock()
		if s.ready {
			out = append(out, CacheEntry[T]{Key: k, Value: s.value})
			var zero T
			s.value = zero
			s.ready = false
		}
		s.mu.Unlock()
	}
	return out
}
func (c *ResourceCache[T]) TakeWhere(predicate func(string) bool) []CacheEntry[T] {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := []string{}
	for k := range c.slots {
		if predicate(k) {
			keys = append(keys, k)
		}
	}
	return c.detach(keys)
}
func (c *ResourceCache[T]) RemoveWhere(predicate func(string) bool) []T {
	entries := c.TakeWhere(predicate)
	out := make([]T, 0, len(entries))
	for _, v := range entries {
		out = append(out, v.Value)
	}
	return out
}
func (c *ResourceCache[T]) Remove(key string) (T, bool) {
	entries := c.TakeWhere(func(k string) bool { return k == key })
	if len(entries) > 0 {
		return entries[0].Value, true
	}
	var zero T
	return zero, false
}
func (c *ResourceCache[T]) RemoveReadyWhere(predicate func(string, T) bool) []T {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := []string{}
	for k, s := range c.slots {
		s.mu.Lock()
		match := s.ready && predicate(k, s.value)
		s.mu.Unlock()
		if match {
			keys = append(keys, k)
		}
	}
	entries := c.detach(keys)
	out := make([]T, 0, len(entries))
	for _, v := range entries {
		out = append(out, v.Value)
	}
	return out
}
func (c *ResourceCache[T]) TakeIdle(idle time.Duration) []CacheEntry[T] {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	keys := []string{}
	for k, s := range c.slots {
		s.mu.Lock()
		match := s.ready && now.Sub(s.lastUsed) > idle
		s.mu.Unlock()
		if match {
			keys = append(keys, k)
		}
	}
	return c.detach(keys)
}
func (c *ResourceCache[T]) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.slots) }
