package workflows

import (
	"fmt"
	"strings"
)

const MaxResumeAttempts int64 = 2

type ResumeKind uint8

const (
	ResumeRun ResumeKind = iota
	FailRun
	FinishRun
)

type ResumeDecision struct {
	Kind   ResumeKind
	Scope  RunScope
	Nodes  []NodeRunState
	Status RunStatus
	Error  string
}

func RestartResumableKind(kind string) bool {
	switch kind {
	case "manual_trigger", "agent_prompt", "prepare_context", "transform", "delay", "log", "condition", "budget_gate", "human_approval", "review_run", "db_query", "broker_peek", "game_engine", "verifier", "canvas", "product_analyze":
		return true
	}
	return false
}
func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func cloneStates(states []NodeRunState) []NodeRunState {
	out := append([]NodeRunState(nil), states...)
	for i := range out {
		v := &out[i]
		v.Output = append(v.Output[:0:0], v.Output...)
		v.Thread = append(v.Thread[:0:0], v.Thread...)
		v.Error = copyPtr(v.Error)
		v.Logs = append(v.Logs[:0:0], v.Logs...)
		v.StartedAt = copyPtr(v.StartedAt)
		v.DurationMS = copyPtr(v.DurationMS)
		v.Attempts = copyPtr(v.Attempts)
		v.Sessions = append(v.Sessions[:0:0], v.Sessions...)
		v.ReviewIDs = append(v.ReviewIDs[:0:0], v.ReviewIDs...)
		if v.Activity != nil {
			a := *v.Activity
			a.LastProgressAt = copyPtr(a.LastProgressAt)
			a.HoldReason = copyPtr(a.HoldReason)
			a.Subagents = append(a.Subagents[:0:0], a.Subagents...)
			for j := range a.Subagents {
				a.Subagents[j].StartedAt = copyPtr(a.Subagents[j].StartedAt)
				a.Subagents[j].FinishedAt = copyPtr(a.Subagents[j].FinishedAt)
			}
			v.Activity = &a
		}
	}
	return out
}

// ClassifyResume is deliberately pure. Workflow policy/attempt-cap/definition
// loading and durable handoff adoption belong to a later concrete recovery
// service. A Resume decision never starts a session or repeats an operation.
func ClassifyResume(g Graph, r WorkflowRun, prior *RunScope) ResumeDecision {
	nodes := cloneStates(r.Nodes)
	kindOf := func(id string) (string, bool) {
		for _, n := range g.Nodes {
			if n.ID == id {
				return n.Kind, true
			}
		}
		return "", false
	}
	running := []string{}
	for _, n := range nodes {
		if n.Status == NodeRunning {
			running = append(running, n.NodeID)
		}
	}
	var entry *string
	if r.WaitingApproval {
		for _, id := range running {
			if k, ok := kindOf(id); ok && k != "human_approval" {
				entry = copyPtr(&id)
				break
			}
		}
		if entry == nil {
			entry = copyPtr(r.ApprovalNodeID)
		}
		if entry == nil && len(running) > 0 {
			entry = copyPtr(&running[0])
		}
	} else if len(running) > 0 {
		entry = copyPtr(&running[0])
	}
	resume := func(scope RunScope) ResumeDecision {
		scope.StartNode = copyPtr(scope.StartNode)
		return ResumeDecision{Kind: ResumeRun, Nodes: nodes, Scope: scope}
	}
	if entry != nil {
		kind, ok := kindOf(*entry)
		if !ok {
			return ResumeDecision{Kind: FailRun, Nodes: nodes, Error: fmt.Sprintf("Interrupted by a daemon restart at unknown step '%s' — re-run the workflow.", *entry)}
		}
		checkpointedLoop := false
		if kind == "loop" {
			for _, c := range r.Checkpoints {
				if c.NodeID == *entry {
					checkpointedLoop = true
				}
			}
			if checkpointedLoop {
				for _, c := range r.Checkpoints {
					if (c.NodeID == *entry || strings.HasPrefix(c.NodeID, *entry+"#")) && c.Status == NodeRunning && c.Kind != "loop" && !RestartResumableKind(c.Kind) {
						checkpointedLoop = false
						break
					}
				}
			}
		}
		if !RestartResumableKind(kind) && !checkpointedLoop {
			for i := range nodes {
				n := &nodes[i]
				if n.NodeID == *entry {
					n.Status = NodeError
					n.Error = copyPtrString("interrupted mid-step by a daemon restart — outcome unknown (this step has external side effects)")
					n.Logs = append(n.Logs, "✗ interrupted mid-step by a daemon restart")
				} else if n.Status == NodePending || n.Status == NodeRunning {
					n.Status = NodeSkipped
				}
			}
			return ResumeDecision{Kind: FailRun, Nodes: nodes, Error: fmt.Sprintf("Interrupted by a daemon restart during '%s' (%s) — its outcome is unknown, so it was not replayed. Retry the step (or \"re-run from here\") once you've checked what landed.", *entry, kind)}
		}
		for i := range nodes {
			if nodes[i].Status == NodeRunning {
				nodes[i].Status = NodePending
				nodes[i].Error = nil
			}
		}
		scope := RunScope{}
		if prior != nil {
			scope = *prior
		}
		scope.ContinueUnfinished = true
		return resume(scope)
	}
	if r.Status == RunPending {
		if prior != nil {
			return resume(*prior)
		}
		return ResumeDecision{Kind: FailRun, Nodes: nodes, Error: "Interrupted by a daemon restart — the retry scope was lost (pre-resume run); use \"retry from this step\" again."}
	}
	if order, e := TopologicalOrder(g); e == nil {
		for _, id := range order {
			for _, n := range nodes {
				if n.NodeID == id && n.Status == NodePending {
					scope := RunScope{}
					if prior != nil {
						scope = *prior
					}
					scope.ContinueUnfinished = true
					return resume(scope)
				}
			}
		}
	}
	status := RunSuccess
	message := ""
	for _, n := range nodes {
		if n.Status == NodeError {
			status = RunError
			message = "one or more nodes failed"
			break
		}
	}
	return ResumeDecision{Kind: FinishRun, Nodes: nodes, Status: status, Error: message}
}
func copyPtrString(s string) *string { return &s }
func SettleInterruptedNodes(states []NodeRunState) []NodeRunState {
	out := cloneStates(states)
	for i := range out {
		n := &out[i]
		switch n.Status {
		case NodeRunning:
			n.Status = NodeError
			if n.Error == nil {
				n.Error = copyPtrString("interrupted by a daemon restart")
			}
			n.Activity = nil
		case NodePending:
			n.Status = NodeSkipped
		}
	}
	return out
}
