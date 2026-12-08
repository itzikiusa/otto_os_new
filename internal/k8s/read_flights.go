package k8s

import (
	"context"
	"sync"
)

const readFlightCapacity = 512

type readFlight struct {
	gate chan struct{}
	refs int
}

// ReadFlights serializes cache misses by key. Its zero value is ready for use.
type ReadFlights struct {
	mu      sync.Mutex
	flights map[string]*readFlight
}

// Flight serializes one query key. Re-check the cache after acquiring. The
// returned release is idempotent. Context cancellation removes the waiter;
// references preserve active/waited-on locks during source idle pruning.
func (c *ReadFlights) Flight(ctx context.Context, key string) (func(), error) {
	c.mu.Lock()
	if c.flights == nil {
		c.flights = make(map[string]*readFlight)
	}
	if len(c.flights) > readFlightCapacity {
		for k, f := range c.flights {
			if f.refs == 0 {
				delete(c.flights, k)
			}
		}
	}
	f := c.flights[key]
	if f == nil {
		f = &readFlight{gate: make(chan struct{}, 1)}
		f.gate <- struct{}{}
		c.flights[key] = f
	}
	f.refs++
	c.mu.Unlock()
	drop := func() { c.mu.Lock(); f.refs--; c.mu.Unlock() }
	// A task canceled while awaiting tokio's lock never acquires it.
	if e := ctx.Err(); e != nil {
		drop()
		return nil, e
	}
	select {
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	case <-f.gate:
	}
	var once sync.Once
	return func() { once.Do(func() { f.gate <- struct{}{}; drop() }) }, nil
}
