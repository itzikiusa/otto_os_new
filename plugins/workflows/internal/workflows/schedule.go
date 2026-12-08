// Package workflows makes workflow scheduling decisions. The caller executes
// steps and commits their outcomes.
package workflows

import (
	"encoding/json"
	"slices"
	"strings"
)

type Node struct {
	ID     string          `json:"id"`
	Kind   string          `json:"kind"`
	Params json.RawMessage `json:"params,omitempty"`
}

type Edge struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
}

type Graph struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}

type PriorNode struct {
	ID      string
	Status  string
	Step    *uint32
	Started bool
}

// Init holds persisted state the caller already adopted for a retry or
// restart. A nil RunSet means the whole graph.
type Init struct {
	States             []PriorNode
	Prior              []PriorNode
	HasOutput          map[string]bool
	Errored            map[string]bool
	InactiveEdges      map[string]bool
	RunSet             map[string]bool
	ContinueUnfinished bool
}

type StartKind string

const (
	Adopt StartKind = "adopt"
	Skip  StartKind = "skip"
	Queue StartKind = "queue"
	Run   StartKind = "run"
)

type SkipWhy string

const (
	OutsideScope SkipWhy = "outside run scope"
	Upstream     SkipWhy = "skipped (upstream did not succeed)"
	Branch       SkipWhy = "skipped (branch not taken)"
)

// Start identifies a node by its index in Graph.Nodes. Step is zero for a
// decision that never consumed a step number.
type Start struct {
	Kind    StartKind
	Index   int
	Step    uint32
	Why     SkipWhy
	Sources []string
}

type Outcome struct {
	Errored       bool
	HasOutput     bool
	InactiveEdges []string
}

type predecessor struct {
	node int
	edge string
}

type nodeState struct {
	id         string
	slotted    bool
	running    bool
	outside    bool
	errored    bool
	hasOutput  bool
	adopt      *PriorNode
	incoming   []predecessor
	successors []int
	remaining  int
}

// Scheduler walks stable topological order. A step gets its number before
// waiting for a slot. Later steps never overtake it, even when they are ready.
type Scheduler struct {
	nodes           []nodeState
	order           []int
	inactive        map[string]bool
	held            *Start
	cursor          int
	step            uint32
	slots, maxSlots int
	running         int
}

func NewScheduler(graph Graph, init Init, maxSteps int) (*Scheduler, error) {
	order, err := TopologicalOrder(graph)
	if err != nil {
		return nil, err
	}
	s := &Scheduler{
		nodes:    make([]nodeState, len(graph.Nodes)),
		inactive: make(map[string]bool, len(init.InactiveEdges)),
		maxSlots: min(100, max(1, maxSteps)),
	}
	for id, inactive := range init.InactiveEdges {
		s.inactive[id] = inactive
	}

	index := make(map[string]int, len(graph.Nodes))
	states := make(map[string]*PriorNode, len(init.States))
	priorRan := make(map[string]bool, len(init.Prior))
	for _, node := range init.Prior {
		priorRan[node.ID] = node.Status != "" && node.Status != "pending"
	}
	for i := range init.States {
		node := init.States[i]
		if node.Step != nil {
			step := *node.Step
			node.Step = &step
		}
		states[node.ID] = &node
	}
	for i, n := range graph.Nodes {
		index[n.ID] = i
		state := states[n.ID]
		outside := init.RunSet != nil && !init.RunSet[n.ID]
		node := nodeState{
			id: n.ID, slotted: TakesStepSlot(n), outside: outside,
			errored: init.Errored[n.ID], hasOutput: init.HasOutput[n.ID],
		}
		if state != nil && state.Status != "" && state.Status != "pending" && (init.ContinueUnfinished || outside) {
			node.adopt = state
		}
		s.nodes[i] = node
	}
	for _, id := range order {
		s.order = append(s.order, index[id])
	}
	for _, edge := range graph.Edges {
		if init.RunSet != nil && !init.RunSet[edge.Source] && !priorRan[edge.Source] {
			continue
		}
		source, sourceExists := index[edge.Source]
		target, targetExists := index[edge.Target]
		if sourceExists && targetExists {
			s.nodes[target].incoming = append(s.nodes[target].incoming, predecessor{node: source, edge: edge.ID})
			s.nodes[target].remaining++
			s.nodes[source].successors = append(s.nodes[source].successors, target)
		}
	}
	return s, nil
}

func TakesStepSlot(node Node) bool {
	switch node.Kind {
	case "agent_prompt", "review_run", "script", "git_checkout", "post_review_comments",
		"loop", "check", "canvas", "git_pr", "http_request", "api_run", "db_query", "broker_peek":
		return true
	case "prepare_context":
		var params map[string]json.RawMessage
		var prompt string
		return json.Unmarshal(node.Params, &params) == nil &&
			json.Unmarshal(params["prompt"], &prompt) == nil && strings.TrimSpace(prompt) != ""
	default:
		return strings.HasPrefix(node.Kind, "product_")
	}
}

func (s *Scheduler) Startable() []Start {
	var starts []Start
	if s.held != nil {
		if s.slots == s.maxSlots {
			return nil
		}
		start := *s.held
		s.held = nil
		start.Kind = Run
		s.start(start.Index)
		starts = append(starts, start)
	}

	for s.cursor < len(s.order) {
		index := s.order[s.cursor]
		node := &s.nodes[index]
		start := Start{Index: index}
		switch {
		case node.adopt != nil:
			start.Kind, start.Step = Adopt, s.adoptNumber(*node.adopt)
			s.settle(index)
		case node.outside:
			start.Kind, start.Why = Skip, OutsideScope
			s.settle(index)
		case node.remaining != 0:
			return starts
		default:
			decision := s.decision(node)
			switch decision.Kind {
			case DecisionErrorSkip:
				start.Kind, start.Why = Skip, Upstream
				node.errored = true
				s.settle(index)
			case DecisionBranchSkip:
				start.Kind, start.Why = Skip, Branch
				s.settle(index)
			case DecisionRun:
				s.step++
				start.Kind, start.Step, start.Sources = Run, s.step, decision.Sources
				if node.slotted && s.slots == s.maxSlots {
					start.Kind = Queue
					held := start
					held.Sources = slices.Clone(start.Sources)
					s.held = &held
				} else {
					s.start(index)
				}
			}
		}
		s.cursor++
		starts = append(starts, start)
		if s.held != nil {
			return starts
		}
	}
	return starts
}

// Settle commits a running step's scheduling outcome. Duplicate, queued and
// unrelated completions do not affect the current dependency counts.
func (s *Scheduler) Settle(index int, outcome Outcome) {
	if index < 0 || index >= len(s.nodes) || !s.nodes[index].running {
		return
	}
	node := &s.nodes[index]
	node.running = false
	s.running--
	if node.slotted {
		s.slots--
	}
	node.errored = node.errored || outcome.Errored
	node.hasOutput = node.hasOutput || outcome.HasOutput
	for _, edge := range outcome.InactiveEdges {
		s.inactive[edge] = true
	}
	s.settle(index)
}

func (s *Scheduler) Finished() bool {
	return s.held == nil && s.cursor == len(s.order) && s.running == 0
}

func (s *Scheduler) Slots() (used, limit int) {
	return s.slots, s.maxSlots
}

// RunOrderWait returns the blocker and later nodes ready to start. With no
// wait, it returns -1 and nil.
func (s *Scheduler) RunOrderWait() (blocker int, ready []int) {
	later := s.cursor
	switch {
	case s.held != nil:
		blocker = s.held.Index
	case later < len(s.order):
		blocker = s.order[later]
		later++
	default:
		return -1, nil
	}
	for _, index := range s.order[later:] {
		if s.nodes[index].remaining == 0 {
			ready = append(ready, index)
		}
	}
	if len(ready) == 0 {
		return -1, nil
	}
	return blocker, ready
}

func (s *Scheduler) adoptNumber(node PriorNode) uint32 {
	switch {
	case node.Step != nil:
		s.step = *node.Step
	case node.Status == "success" || node.Status == "error" || node.Status == "skipped" && node.Started:
		s.step++
	default:
		return 0
	}
	return s.step
}

func (s *Scheduler) start(index int) {
	node := &s.nodes[index]
	node.running = true
	s.running++
	if node.slotted {
		s.slots++
	}
}

func (s *Scheduler) settle(index int) {
	for _, next := range s.nodes[index].successors {
		s.nodes[next].remaining--
	}
}

func (s *Scheduler) decision(node *nodeState) NodeDecision {
	views := make([]EdgeView, 0, len(node.incoming))
	for _, p := range node.incoming {
		source := &s.nodes[p.node]
		views = append(views, EdgeView{
			Source: source.id, Errored: source.errored, HasOutput: source.hasOutput, EdgeActive: !s.inactive[p.edge],
		})
	}
	decision := DecideNode(views)
	if len(decision.Sources) == 0 {
		decision.Sources = nil
	}
	return decision
}
