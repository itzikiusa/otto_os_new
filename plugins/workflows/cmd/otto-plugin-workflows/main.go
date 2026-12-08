// Command otto-plugin-workflows serves the private workflow planning protocol.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"

	"github.com/itzikiusa/otto-plugin-workflows/internal/workertelemetry"
	"github.com/itzikiusa/otto-plugin-workflows/internal/workflows"
)

const (
	protocolVersion = 1
	maxFrame        = 16 * 1024 * 1024
	maxNodes        = 512
	maxEdges        = 2048
)

type request struct {
	Version   int             `json:"version"`
	Input     json.RawMessage `json:"input"`
	Telemetry json.RawMessage `json:"telemetry,omitempty"`
}

type response struct {
	Version   int                          `json:"version"`
	Output    any                          `json:"output,omitempty"`
	Error     string                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

type savedRetry struct {
	Start             *int   `json:"start"`
	IncludeDownstream *bool  `json:"include_downstream"`
	Blocked           []*int `json:"blocked"`
}

func evaluate(input json.RawMessage) (any, error) {
	var req struct {
		NodeCount *int        `json:"node_count"`
		Edges     [][]*int    `json:"edges"`
		Retry     *savedRetry `json:"retry"`
	}
	if err := json.Unmarshal(input, &req); err != nil || req.NodeCount == nil ||
		*req.NodeCount < 0 || *req.NodeCount > maxNodes || len(req.Edges) > maxEdges {
		return nil, errors.New("invalid workflow graph")
	}
	edges := make([][2]int, 0, len(req.Edges))
	for _, edge := range req.Edges {
		if len(edge) != 2 || !validNodeIndex(edge[0], *req.NodeCount) || !validNodeIndex(edge[1], *req.NodeCount) {
			return nil, errors.New("invalid workflow graph edge")
		}
		edges = append(edges, [2]int{*edge[0], *edge[1]})
	}
	if req.Retry != nil {
		return retryPlan(*req.NodeCount, edges, req.Retry)
	}
	return order(*req.NodeCount, edges)
}

func retryPlan(count int, edges [][2]int, retry *savedRetry) (workflows.RetryPlan, error) {
	if !validNodeIndex(retry.Start, count) || retry.IncludeDownstream == nil || len(retry.Blocked) > count {
		return workflows.RetryPlan{}, errors.New("invalid workflow retry plan")
	}
	blocked := make([]bool, count)
	for _, index := range retry.Blocked {
		if !validNodeIndex(index, count) {
			return workflows.RetryPlan{}, errors.New("invalid workflow retry plan")
		}
		blocked[*index] = true
	}
	return workflows.PlanRetry(edges, blocked, *retry.Start, *retry.IncludeDownstream), nil
}

func order(nodeCount int, edges [][2]int) ([]int, error) {
	graph := workflows.Graph{
		Nodes: make([]workflows.Node, nodeCount),
		Edges: make([]workflows.Edge, 0, len(edges)),
	}
	for i := range graph.Nodes {
		graph.Nodes[i].ID = strconv.Itoa(i)
	}
	for _, edge := range edges {
		graph.Edges = append(graph.Edges, workflows.Edge{
			Source: graph.Nodes[edge[0]].ID,
			Target: graph.Nodes[edge[1]].ID,
		})
	}
	ids, err := workflows.TopologicalOrder(graph)
	if err != nil {
		return nil, err
	}
	indices := make([]int, len(ids))
	for i, id := range ids {
		indices[i], err = strconv.Atoi(id)
		if err != nil {
			return nil, err
		}
	}
	return indices, nil
}

func validNodeIndex(index *int, count int) bool { return index != nil && *index >= 0 && *index < count }

func process(frame []byte) response {
	var req request
	if err := json.Unmarshal(frame, &req); err != nil || req.Version != protocolVersion {
		return response{Version: protocolVersion, Error: "invalid worker request"}
	}
	invocation := workertelemetry.Start(req.Telemetry)
	output, err := evaluate(req.Input)
	reply := response{Version: protocolVersion, Telemetry: invocation.Finish(err == nil)}
	if err != nil {
		reply.Error = err.Error()
	} else {
		reply.Output = output
	}
	return reply
}

func serve(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		reply, err := json.Marshal(process(scanner.Bytes()))
		if err != nil || len(reply) >= maxFrame {
			reply = []byte(`{"version":1,"error":"invalid or oversized worker response"}`)
		}
		if _, err := output.Write(append(reply, '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func main() {
	if len(os.Args) != 1 || serve(os.Stdin, os.Stdout) != nil {
		os.Exit(1)
	}
}
