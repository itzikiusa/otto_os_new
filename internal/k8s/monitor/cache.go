package monitor

// Source: monitor/cache.rs. Every instance belongs to a single daemon profile;
// all dashboard readers and collectors in that profile must share it.
import (
	"context"
	"otto/internal/k8s"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const dashboardMaxAge = 10 * time.Minute
const FleetFloor = 15 * time.Second
const dashboardCapacity = 512

type dashboardEntry struct {
	stamp string
	at    time.Time
	value any
}
type dashboardClosed struct {
	until time.Time
	value any
}
type DashboardCache struct {
	mu         sync.Mutex
	entries    map[string]dashboardEntry
	closed     map[string]dashboardClosed
	flights    k8s.ReadFlights
	generation atomic.Uint64
	now        func() time.Time
}

func NewDashboardCache() *DashboardCache {
	return &DashboardCache{entries: map[string]dashboardEntry{}, closed: map[string]dashboardClosed{}, now: time.Now}
}
func (c *DashboardCache) BumpGeneration()    { c.generation.Add(1) }
func (c *DashboardCache) Generation() uint64 { return c.generation.Load() }

// Values are JSON values (maps, arrays, scalar leaves). Copies mirror Value's
// ownership: callers cannot mutate an entry through either Put or Get.
func cloneDashboardValue(v any) any {
	switch x := v.(type) {
	case HealthDigest:
		m := make(HealthDigest, len(x))
		for k, v := range x {
			m[k] = cloneDashboardValue(v)
		}
		return m
	case []string:
		return append([]string{}, x...)
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, v := range x {
			m[k] = cloneDashboardValue(v)
		}
		return m
	case []any:
		a := make([]any, len(x))
		for i, v := range x {
			a[i] = cloneDashboardValue(v)
		}
		return a
	default:
		return x
	}
}
func (c *DashboardCache) Get(key, cycle string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || e.stamp != cycle || c.now().Sub(e.at) >= dashboardMaxAge {
		return nil, false
	}
	return cloneDashboardValue(e.value), true
}
func (c *DashboardCache) Put(key, cycle string, value any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) > dashboardCapacity {
		clear(c.entries)
	}
	c.entries[key] = dashboardEntry{cycle, c.now(), cloneDashboardValue(value)}
}
func (c *DashboardCache) GetFleet(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	age := c.now().Sub(e.at)
	same := e.stamp == strconv.FormatUint(c.Generation(), 10)
	if age < FleetFloor || same && age < dashboardMaxAge {
		return cloneDashboardValue(e.value), true
	}
	return nil, false
}
func (c *DashboardCache) PutFleet(key string, generation uint64, value any) {
	c.Put(key, strconv.FormatUint(generation, 10), value)
}
func (c *DashboardCache) GetClosed(sql string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.closed[sql]
	if !ok || !c.now().Before(e.until) {
		return nil, false
	}
	return cloneDashboardValue(e.value), true
}
func (c *DashboardCache) PutClosed(sql string, value any, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.closed) > dashboardCapacity {
		for k, e := range c.closed {
			if !now.Before(e.until) {
				delete(c.closed, k)
			}
		}
		if len(c.closed) > dashboardCapacity {
			clear(c.closed)
		}
	}
	ttl = min(ttl, 6*dashboardMaxAge)
	c.closed[sql] = dashboardClosed{now.Add(ttl), cloneDashboardValue(value)}
}

func (c *DashboardCache) Flight(ctx context.Context, key string) (func(), error) {
	return c.flights.Flight(ctx, key)
}
