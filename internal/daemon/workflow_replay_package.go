package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"otto/internal/spa"
	"otto/internal/telemetry"
	"otto/internal/workflows"
)

const workflowReplayPlanner = "plugin.workflows.retry_plan"

type indexedWorkflowGraph struct {
	NodeCount int      `json:"node_count"`
	Edges     [][2]int `json:"edges"`
}

type indexedWorkflowReplay struct {
	indexedWorkflowGraph
	Retry struct {
		Start             int   `json:"start"`
		IncludeDownstream bool  `json:"include_downstream"`
		Blocked           []int `json:"blocked"`
	} `json:"retry"`
}

func indexWorkflowGraph(graph workflows.Graph) (indexedWorkflowGraph, map[string]int, bool) {
	indexed := indexedWorkflowGraph{NodeCount: len(graph.Nodes)}
	if len(graph.Nodes) > 512 || len(graph.Edges) > 2048 {
		return indexed, nil, false
	}
	indices := make(map[string]int, len(graph.Nodes))
	for i, node := range graph.Nodes {
		if _, exists := indices[node.ID]; exists {
			return indexed, nil, false
		}
		indices[node.ID] = i
	}
	indexed.Edges = make([][2]int, 0, len(graph.Edges))
	for _, edge := range graph.Edges {
		source, from := indices[edge.Source]
		target, to := indices[edge.Target]
		if !from || !to {
			return indexed, nil, false
		}
		indexed.Edges = append(indexed.Edges, [2]int{source, target})
	}
	return indexed, indices, true
}

func workflowReplayRequest(graph workflows.Graph, step string) (indexedWorkflowReplay, bool) {
	indexed, indices, ok := indexWorkflowGraph(graph)
	req := indexedWorkflowReplay{indexedWorkflowGraph: indexed}
	start, exists := indices[step]
	if !ok || !exists {
		return req, false
	}
	req.Retry.Start = start
	req.Retry.IncludeDownstream = true
	req.Retry.Blocked = []int{}
	return req, true
}

func workflowPlanOutput(frame []byte) json.RawMessage {
	if !bytes.HasSuffix(frame, []byte("\n")) {
		return nil
	}
	frame = frame[:len(frame)-1]
	if bytes.ContainsAny(frame, "\r\n") {
		return nil
	}
	reply, ok := uniqueSavedPlanObject(frame)
	if !ok || len(reply) != 2 || string(reply["version"]) != "1" {
		return nil
	}
	return reply["output"]
}

func (req indexedWorkflowReplay) verify(frame []byte) ([]int, bool) {
	output, ok := uniqueSavedPlanObject(workflowPlanOutput(frame))
	if !ok || len(output) != 2 || string(output["decision"]) != `"retry_downstream"` {
		return nil, false
	}
	var edges []*int
	if json.Unmarshal(output["reachable_edges"], &edges) != nil || edges == nil || len(edges) >= req.NodeCount {
		return nil, false
	}

	seen := make([]bool, req.NodeCount)
	seen[req.Retry.Start] = true
	nodes := []int{req.Retry.Start}
	for _, edge := range edges {
		if edge == nil || *edge < 0 || *edge >= len(req.Edges) {
			return nil, false
		}
		from, to := req.Edges[*edge][0], req.Edges[*edge][1]
		if !seen[from] || seen[to] {
			return nil, false
		}
		seen[to] = true
		nodes = append(nodes, to)
	}
	for _, edge := range req.Edges {
		if seen[edge[0]] && !seen[edge[1]] {
			return nil, false
		}
	}
	return nodes, true
}

// Only validated graph positions cross the package boundary. Proof validation
// establishes the exact reachable set before the host can reset checkpoints.
func installedWorkflowReplayPlanner(ui *spa.FirstPartyPluginUI, dir string) workflows.RetryReplayPlanner {
	return func(ctx context.Context, graph workflows.Graph, step string) ([]string, bool) {
		req, ok := workflowReplayRequest(graph, step)
		if !ok || ctx.Err() != nil {
			return nil, false
		}
		selected, ok := ui.ResolveActive("workflows")
		if !ok || selected.Worker.Path == "" {
			return nil, false
		}
		threads, ok := ui.ResolveActive("threads")
		if !ok || threads.Worker.Path == "" {
			return nil, false
		}
		nodes, err := telemetry.MeasureResult(ctx, workflowReplayPlanner, func(ctx context.Context) ([]string, error) {
			frame, err := json.Marshal(struct {
				Version int                   `json:"version"`
				Input   indexedWorkflowReplay `json:"input"`
			}{1, req})
			if err != nil {
				return nil, err
			}
			reply, err := callSelectedSavedPlanner(ctx, dir, selected.Worker, append(frame, '\n'))
			if err != nil {
				return nil, err
			}
			positions, ok := req.verify(reply)
			if !ok {
				return nil, errors.New("invalid Workflows worker retry proof")
			}
			current, wfOK := ui.ResolveActive("workflows")
			currentThreads, threadsOK := ui.ResolveActive("threads")
			if !wfOK || !threadsOK || current.Worker != selected.Worker || currentThreads.Worker != threads.Worker {
				return nil, errors.New("Workflows or Threads worker selection changed")
			}
			ids := make([]string, 0, len(positions))
			for _, index := range positions {
				ids = append(ids, graph.Nodes[index].ID)
			}
			return ids, nil
		})
		return nodes, err == nil
	}
}
