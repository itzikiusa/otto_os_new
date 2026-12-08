package workflows

import (
	"encoding/json"
	"errors"
	"otto/internal/orderedjson"
)

// TopologicalOrder is the source stable Kahn traversal: graph order starts
// zero-indegree nodes, edge order appends newly runnable successors. Dangling
// edges are ignored here; graph preflight separately reports them.
func TopologicalOrder(g Graph) ([]string, error) {
	degree := map[string]int{}
	adj := map[string][]string{}
	for _, n := range g.Nodes {
		degree[n.ID] = 0
	}
	for _, e := range g.Edges {
		_, s := degree[e.Source]
		_, t := degree[e.Target]
		if s && t {
			degree[e.Target]++
			adj[e.Source] = append(adj[e.Source], e.Target)
		}
	}
	queue := []string{}
	for _, n := range g.Nodes {
		if degree[n.ID] == 0 {
			queue = append(queue, n.ID)
		}
	}
	out := []string{}
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		out = append(out, id)
		for _, n := range adj[id] {
			degree[n]--
			if degree[n] == 0 {
				queue = append(queue, n)
			}
		}
	}
	if len(out) != len(g.Nodes) {
		return nil, errors.New("workflow graph has a cycle")
	}
	return out, nil
}
func DescendantsInclusive(g Graph, start string) map[string]bool {
	adj := map[string][]string{}
	for _, e := range g.Edges {
		adj[e.Source] = append(adj[e.Source], e.Target)
	}
	seen := map[string]bool{}
	todo := []string{start}
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		todo = append(todo, adj[id]...)
	}
	return seen
}

// nil means whole graph; an allocated empty scope means adopt everything.
func ScopeSet(g Graph, start *string, only, adopt bool) map[string]bool {
	if start == nil {
		return nil
	}
	set := map[string]bool{*start: true}
	if !only {
		set = DescendantsInclusive(g, *start)
	}
	if adopt {
		delete(set, *start)
	}
	return set
}

type EdgeView struct {
	Source                         string
	Errored, HasOutput, EdgeActive bool
}
type DecisionKind uint8

const (
	DecisionRun DecisionKind = iota
	DecisionErrorSkip
	DecisionBranchSkip
)

type NodeDecision struct {
	Kind    DecisionKind
	Sources []string
}

func DecideNode(views []EdgeView) NodeDecision {
	for _, v := range views {
		if v.Errored {
			return NodeDecision{Kind: DecisionErrorSkip}
		}
	}
	sources := []string{}
	for _, v := range views {
		if v.HasOutput && v.EdgeActive {
			sources = append(sources, v.Source)
		}
	}
	if len(views) > 0 && len(sources) == 0 {
		return NodeDecision{Kind: DecisionBranchSkip}
	}
	return NodeDecision{Kind: DecisionRun, Sources: sources}
}
func cloneRaw(v json.RawMessage) json.RawMessage {
	if len(v) == 0 {
		return json.RawMessage("null")
	}
	return append(json.RawMessage(nil), v...)
}
func AssembleInput(upstream []string, outputs map[string]json.RawMessage, input json.RawMessage) json.RawMessage {
	present := []string{}
	for _, id := range upstream {
		if _, ok := outputs[id]; ok {
			present = append(present, id)
		}
	}
	if len(present) == 0 {
		return cloneRaw(input)
	}
	if len(present) == 1 {
		return cloneRaw(outputs[present[0]])
	}
	joined := orderedjson.New()
	for _, id := range present {
		joined.Set(id, cloneRaw(outputs[id]))
	}
	out, _ := orderedjson.Marshal(joined)
	return out
}
