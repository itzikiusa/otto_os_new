package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sync"

	"otto/internal/spa"
	"otto/internal/telemetry"
	"otto/internal/workflows"
)

const workflowGraphOrderOperation = "plugin.workflows.graph_order"
const savedWorkflowOrderLimit = 32

type workflowEnqueueOrder struct{ after, tie int }

func (a workflowEnqueueOrder) before(b workflowEnqueueOrder) bool {
	return a.after < b.after || (a.after == b.after && a.tie < b.tie)
}

func (graph indexedWorkflowGraph) verifiedOrder(frame []byte) ([]int, bool) {
	var values []*int
	if err := json.Unmarshal(workflowPlanOutput(frame), &values); err != nil || values == nil || len(values) != graph.NodeCount {
		return nil, false
	}
	positions := make([]int, len(values))
	ranks := make([]int, len(values))
	for i, node := range values {
		if node == nil || *node < 0 || *node >= len(values) || ranks[*node] != 0 {
			return nil, false
		}
		positions[i] = *node
		ranks[*node] = i + 1
	}
	enqueued := make([]workflowEnqueueOrder, len(values))
	for node := range enqueued {
		enqueued[node] = workflowEnqueueOrder{tie: node}
	}
	// Roots enter in node order; each dependent enters at its last prerequisite,
	// in the original edge order. This validates the native stable FIFO traversal.
	for edge, pair := range graph.Edges {
		from, to := pair[0], pair[1]
		if ranks[from] >= ranks[to] {
			return nil, false
		}
		if key := (workflowEnqueueOrder{ranks[from], edge}); enqueued[to].before(key) {
			enqueued[to] = key
		}
	}
	for i := 1; i < len(positions); i++ {
		if !enqueued[positions[i-1]].before(enqueued[positions[i]]) {
			return nil, false
		}
	}
	return positions, true
}

type workflowOrderCacheKey struct {
	graph              [32]byte
	workflows, threads spa.VerifiedFirstPartyWorker
}

type workflowOrderCache struct {
	sync.Mutex
	orders   map[workflowOrderCacheKey][]int
	inserted []workflowOrderCacheKey
}

func (c *workflowOrderCache) get(key workflowOrderCacheKey) ([]int, bool) {
	c.Lock()
	defer c.Unlock()
	positions, ok := c.orders[key]
	return positions, ok
}

func (c *workflowOrderCache) put(key workflowOrderCacheKey, positions []int) {
	c.Lock()
	defer c.Unlock()
	if _, exists := c.orders[key]; exists {
		return
	}
	if len(c.inserted) == savedWorkflowOrderLimit {
		delete(c.orders, c.inserted[0])
		c.inserted = c.inserted[1:]
	}
	c.orders[key] = positions
	c.inserted = append(c.inserted, key)
}

func selectWorkflowOrderWorkers(ui *spa.FirstPartyPluginUI) (workflows, threads spa.VerifiedFirstPartyWorker, ok bool) {
	selected, ok := ui.ResolveActive("workflows")
	if !ok || selected.Worker.Path == "" {
		return workflows, threads, false
	}
	dependency, ok := ui.ResolveActive("threads")
	if !ok || dependency.Worker.Path == "" {
		return workflows, threads, false
	}
	return selected.Worker, dependency.Worker, true
}

func installedWorkflowGraphOrder(ui *spa.FirstPartyPluginUI, dir string) workflows.GraphOrderPlanner {
	cache := workflowOrderCache{orders: make(map[workflowOrderCacheKey][]int)}
	return func(ctx context.Context, graph workflows.Graph) ([]string, bool) {
		indexed, _, ok := indexWorkflowGraph(graph)
		if !ok || ctx.Err() != nil {
			return nil, false
		}
		worker, threads, ok := selectWorkflowOrderWorkers(ui)
		if !ok {
			return nil, false
		}
		frame, err := json.Marshal(struct {
			Version int                  `json:"version"`
			Input   indexedWorkflowGraph `json:"input"`
		}{1, indexed})
		if err != nil {
			return nil, false
		}
		key := workflowOrderCacheKey{sha256.Sum256(frame), worker, threads}
		positions, ok := cache.get(key)
		if !ok {
			positions, err = telemetry.MeasureResult(ctx, workflowGraphOrderOperation, func(ctx context.Context) ([]int, error) {
				reply, err := callSelectedSavedPlanner(ctx, dir, worker, append(frame, '\n'))
				if err != nil {
					return nil, err
				}
				order, ok := indexed.verifiedOrder(reply)
				if !ok {
					return nil, errors.New("invalid Workflows worker graph order")
				}
				current, dependency, ok := selectWorkflowOrderWorkers(ui)
				if !ok || current != worker || dependency != threads {
					return nil, errors.New("Workflows or Threads worker selection changed")
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				cache.put(key, order)
				return order, nil
			})
			if err != nil {
				return nil, false
			}
		}
		ids := make([]string, len(positions))
		for i, index := range positions {
			ids[i] = graph.Nodes[index].ID
		}
		return ids, true
	}
}
