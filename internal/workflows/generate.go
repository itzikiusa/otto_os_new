package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// GenerationAgent borrows the application's single lifetime-owned orchestrator.
// Generate does not start workflow execution or own/close the shared runner.
type GenerationAgent interface {
	RunAgent(context.Context, string, string, *string, time.Duration) (string, error)
}

func GenerationPrompt(description string) string {
	kinds := make([]string, 0)
	for _, spec := range Catalog() {
		kinds = append(kinds, fmt.Sprintf("- %s (in %d, out %d): %s", spec.Kind, spec.Inputs, spec.Outputs, spec.Description))
	}
	return strings.NewReplacer("{kinds}", strings.Join(kinds, "\n"), "{description}", description).Replace(generationPrompt)
}
func GenerateGraph(ctx context.Context, agent GenerationAgent, cwd, description string) Graph {
	var graph Graph
	if agent != nil {
		text, e := agent.RunAgent(ctx, GenerationPrompt(description), cwd, nil, 120*time.Second)
		if e == nil {
			if parsed, ok := extractGeneratedGraph(text); ok && len(parsed.Nodes) > 0 {
				graph = sanitizeGeneratedGraph(parsed)
			}
		}
	}
	if graph.Nodes == nil {
		graph = Graph{Nodes: []Node{{ID: "trigger", Kind: "manual_trigger", Name: "Start", Params: json.RawMessage(`null`)}, {ID: "agent", Kind: "agent_prompt", Name: "Agent", Params: marshalGenerationParams(description)}}, Edges: []Edge{{ID: "e1", Source: "trigger", Target: "agent"}}}
	}
	layoutGeneratedGraph(&graph)
	return graph
}
func marshalGenerationParams(description string) json.RawMessage {
	value, _ := json.Marshal(map[string]string{"prompt": description})
	return value
}
func extractGeneratedGraph(text string) (Graph, bool) {
	text = strings.TrimSpace(text)
	if graph, e := ParseGraph([]byte(text)); e == nil {
		return graph, true
	}
	start := strings.IndexByte(text, '{')
	if start < 0 {
		return Graph{}, false
	}
	depth := 0
	// Preserve the source's brace-scanning fallback, including braces in quoted strings.
	for offset, char := range text[start:] {
		if char == '{' {
			depth++
		}
		if char == '}' {
			depth--
			if depth == 0 {
				graph, e := ParseGraph([]byte(text[start : start+offset+1]))
				return graph, e == nil
			}
		}
	}
	return Graph{}, false
}
func stripGenerationPlaceholders(raw json.RawMessage) json.RawMessage {
	var object map[string]json.RawMessage
	pure := func(raw json.RawMessage) bool {
		var value string
		return json.Unmarshal(raw, &value) == nil && strings.HasPrefix(strings.TrimSpace(value), "{{") && strings.HasSuffix(strings.TrimSpace(value), "}}")
	}
	if len(raw) > 0 && raw[0] == '{' && json.Unmarshal(raw, &object) == nil {
		for key, value := range object {
			if pure(value) {
				delete(object, key)
			} else {
				object[key] = stripGenerationPlaceholders(value)
			}
		}
		out, _ := json.Marshal(object)
		return out
	}
	var array []json.RawMessage
	if len(raw) > 0 && raw[0] == '[' && json.Unmarshal(raw, &array) == nil {
		out := []json.RawMessage{}
		for _, value := range array {
			if !pure(value) {
				out = append(out, stripGenerationPlaceholders(value))
			}
		}
		encoded, _ := json.Marshal(out)
		return encoded
	}
	return raw
}
func sanitizeGeneratedGraph(graph Graph) Graph {
	nodes := make([]Node, 0, len(graph.Nodes))
	ids := map[string]bool{}
	for _, node := range graph.Nodes {
		if KnownKind(node.Kind) {
			node.Params = stripGenerationPlaceholders(node.Params)
			nodes = append(nodes, node)
			ids[node.ID] = true
		}
	}
	edges := make([]Edge, 0, len(graph.Edges))
	for _, edge := range graph.Edges {
		if !ids[edge.Source] || !ids[edge.Target] {
			continue
		}
		if edge.Condition != nil {
			condition := strings.TrimSpace(*edge.Condition)
			if strings.HasPrefix(condition, "result") || strings.HasPrefix(condition, "value") {
				condition = "output." + condition
				edge.Condition = &condition
			}
		}
		edges = append(edges, edge)
	}
	return Graph{Nodes: nodes, Edges: edges}
}
func layoutGeneratedGraph(graph *Graph) {
	layers := map[string]int{}
	for _, node := range graph.Nodes {
		layers[node.ID] = 0
	}
	for range graph.Nodes {
		for _, edge := range graph.Edges {
			source := layers[edge.Source]
			if layers[edge.Target] <= source {
				layers[edge.Target] = source + 1
			}
		}
	}
	rows := map[int]float64{}
	for i := range graph.Nodes {
		node := &graph.Nodes[i]
		layer := layers[node.ID]
		node.X = float64(layer)*280 + 40
		node.Y = rows[layer]*130 + 40
		rows[layer]++
	}
}
func GeneratedTitle(description string) string {
	words := strings.Fields(description)
	if len(words) > 6 {
		words = words[:6]
	}
	title := strings.Join(words, " ")
	if len(title) > 60 {
		runes := []rune(title)
		cut := min(56, len(runes)-1)
		return string(runes[:cut]) + "…"
	}
	return title
}

const generationPrompt = "You are building an automation workflow as a directed graph. Available node kinds:\n{kinds}\n\nProduce ONLY a JSON object of shape {\"nodes\":[{\"id\":\"n1\",\"kind\":\"<kind>\",\"name\":\"<label>\",\"params\":{}}],\"edges\":[{\"id\":\"e1\",\"source\":\"n1\",\"target\":\"n2\"}]}. Start with a manual_trigger. Use only the listed kinds. Wire nodes left-to-right to accomplish the goal. No prose, no markdown fences.\n\nEngine rules — a graph that violates these will run but silently misbehave:\n- Params are LITERAL values. There is NO template interpolation: never write `{{input.x}}` or any `{{...}}` placeholder — it reaches the node as that exact string.\n- Agent nodes receive the run input and prior step results as context files (run-brief.md, repos.json, jira-<KEY>.md, stepN-*.md) in the run context directory; write prompts that tell the agent to read those. Omit `cwd` — agents run in the run's prepared repo worktree.\n- prepare_context: omit `key`; it resolves the Jira key from the run input itself.\n- A condition node's `expression` evaluates on the node's INPUT (its upstream's output), so place it directly after the node whose fields it tests. Edge `condition` strings evaluate on the source node's OUTPUT and need the `output.` prefix, e.g. `output.result == true`.\n- review_run params: {\"threshold\":80,\"reviewers\":[{\"lens\":\"<skill>\",\"providers\":[\"claude\",\"codex\"]}],\"summarizer\":{\"provider\":\"claude\"},\"scoring\":{\"bug\":10,\"warn\":5,\"info\":1}} — the flat `providers`/`lenses` form is legacy and runs a single provider.\n\nGoal: {description}"
