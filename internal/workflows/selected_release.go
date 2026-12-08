package workflows

import (
	"encoding/json"
	"errors"
	"fmt"

	"otto/internal/state"
)

// ErrSelectedReleaseWorkflowCheck blocks writable admission until Go can
// recover a saved active Check without changing the run's signed state.
var ErrSelectedReleaseWorkflowCheck = errors.New("workflows: active Check requires a compatible workflow runner before opening the selected release for writes")

// CheckSelectedReleaseWorkflow is a read-only Check capability decision. It
// follows the resolved graph, the loop driver's typed executable kind field,
// and the durable checkpoint type used by startup recovery.
func CheckSelectedReleaseWorkflow(definition state.SelectedReleaseWorkflow) error {
	graph, parseErr := ParseGraph([]byte(definition.GraphJSON))
	if parseErr != nil {
		return fmt.Errorf("%w: unreadable workflow graph", state.ErrSelectedReleaseWorkflowUnresolved)
	}
	for _, node := range graph.Nodes {
		switch node.Kind {
		case "check":
			return ErrSelectedReleaseWorkflowCheck
		case "loop":
			var steps []json.RawMessage
			if err := json.Unmarshal(bindingFields(node.Params)["steps"], &steps); err != nil || len(steps) == 0 {
				return fmt.Errorf("%w: unreadable workflow loop steps", state.ErrSelectedReleaseWorkflowUnresolved)
			}
			for _, step := range steps {
				kind, ok := stringSpec(bindingFields(step), "kind")
				if !ok {
					return fmt.Errorf("%w: unreadable workflow loop step kind", state.ErrSelectedReleaseWorkflowUnresolved)
				}
				if kind == "check" {
					return ErrSelectedReleaseWorkflowCheck
				}
			}
		}
	}
	// A null version can resolve to an edited live graph while recovery still
	// reads the old active run's checkpoints. Later history is out of scope.
	for _, raw := range definition.CheckpointJSON {
		checkpoint, parseErr := ParseWorkflowCheckpoint([]byte(raw))
		if parseErr != nil {
			return fmt.Errorf("%w: unreadable workflow checkpoint", state.ErrSelectedReleaseWorkflowUnresolved)
		}
		if checkpoint.Status == NodeRunning && checkpoint.Kind == "check" {
			return ErrSelectedReleaseWorkflowCheck
		}
	}
	return nil
}
