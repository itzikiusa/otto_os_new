package workflows

import (
	"otto/internal/agentrun"
	"otto/internal/orderedjson"
	"strings"
	"time"
)

// NodeAgentTurnInput is the source run_node_agent call, after a concrete node
// built its real prompt. PR drafts deliberately omit a handoff marker.
type NodeAgentTurnInput struct {
	WorkflowName, RunID, Provider, Prompt, CWD string
	Node                                       Node
	DoneFile                                   *string
	StuckAfter                                 time.Duration
}

func BuildNodeAgentTurn(in NodeAgentTurnInput) AgentTurnSpec {
	label := in.Node.Name
	if label == "" {
		label = in.Node.Kind
	}
	id := []rune(in.RunID)
	if len(id) > 6 {
		id = id[len(id)-6:]
	}
	metadata := orderedjson.New()
	metadata.Set("source", "workflow")
	metadata.Set("run_id", in.RunID)
	metadata.Set("wf_name", in.WorkflowName)
	metadata.Set("node_id", in.Node.ID)
	metadata.Set("node_kind", in.Node.Kind)
	metadata.Set("cwd", in.CWD)
	if model, ok := stringSpec(bindingFields(in.Node.Params), "model"); ok && strings.TrimSpace(model) != "" {
		metadata.Set("model", strings.TrimSpace(model))
	}
	stuck := in.StuckAfter
	if stuck <= 0 {
		stuck = 5 * time.Minute
	}
	return AgentTurnSpec{Request: agentrun.TurnRequest{Title: "WF " + in.WorkflowName + " · " + label + " · run " + string(id), CWD: in.CWD, Provider: in.Provider, Prompt: in.Prompt + WorkflowStepRules, Meta: encodeRaw(metadata), StuckAfter: stuck}, Options: agentrun.TurnOptions{DoneFile: in.DoneFile, TranscriptFallback: false, QuietDone: nil, KillOnStall: true, Oracle: true}}
}
