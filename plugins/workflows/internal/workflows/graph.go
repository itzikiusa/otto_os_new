package workflows

import "errors"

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
