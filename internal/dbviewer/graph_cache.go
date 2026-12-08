package dbviewer

import (
	"context"
	"strings"
	"sync"
	"time"

	"otto/internal/dbdrivers/model"
)

const schemaGraphTTL = 120 * time.Second

type cachedGraph struct {
	at    time.Time
	graph *model.SchemaGraph
}
type graphCache struct {
	mu      sync.Mutex
	entries map[string]cachedGraph
	gates   map[string]chan struct{}
	now     func() time.Time
}

func newGraphCache() *graphCache {
	return &graphCache{entries: map[string]cachedGraph{}, gates: map[string]chan struct{}{}, now: time.Now}
}
func (c *graphCache) sweepLocked() int {
	before := len(c.entries)
	now := c.now()
	for key, v := range c.entries {
		if now.Sub(v.at) >= schemaGraphTTL {
			delete(c.entries, key)
		}
	}
	return before - len(c.entries)
}
func (c *graphCache) get(key string) *model.SchemaGraph {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked()
	return c.entries[key].graph
}
func (c *graphCache) put(key string, graph *model.SchemaGraph) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = cachedGraph{at: c.now(), graph: graph}
}
func (c *graphCache) gate(key string) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	gate := c.gates[key]
	if gate == nil {
		gate = make(chan struct{}, 1)
		c.gates[key] = gate
	}
	return gate
}
func (c *graphCache) releaseGate(key string, gate chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gates[key] == gate {
		delete(c.gates, key)
	}
}
func (c *graphCache) invalidatePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.entries {
		if strings.HasPrefix(key, prefix) {
			delete(c.entries, key)
		}
	}
}
func (c *graphCache) sweep() int { c.mu.Lock(); defer c.mu.Unlock(); return c.sweepLocked() }
func cloneGraph(g *model.SchemaGraph) model.SchemaGraph {
	out := *g
	out.Tables = append([]model.GraphTable{}, g.Tables...)
	for i, table := range g.Tables {
		out.Tables[i].Columns = append([]model.GraphColumn{}, table.Columns...)
	}
	out.Edges = append([]model.GraphEdge{}, g.Edges...)
	for i, edge := range g.Edges {
		out.Edges[i].FromColumns = append([]string{}, edge.FromColumns...)
		out.Edges[i].ToColumns = append([]string{}, edge.ToColumns...)
	}
	return out
}

func (c *graphCache) getOrBuild(ctx context.Context, key string, build func(context.Context) (model.SchemaGraph, error)) (*model.SchemaGraph, error) {
	if graph := c.get(key); graph != nil {
		return graph, nil
	}
	gate := c.gate(key)
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-gate }()
	if graph := c.get(key); graph != nil {
		return graph, nil
	}
	built, e := build(ctx)
	if e != nil {
		c.releaseGate(key, gate)
		return nil, e
	}
	c.put(key, &built)
	c.releaseGate(key, gate)
	return &built, nil
}
