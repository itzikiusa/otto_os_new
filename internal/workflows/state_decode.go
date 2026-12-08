package workflows

import (
	"errors"
	"otto/internal/serdejson"
)

// Stored DTOs use serde_json::from_str's plain diagnostics. HTTP readers may
// retain shared path metadata through decodeStateDTO's separate path flavor.
func statePlainError(e *serdejson.Error) error {
	if e == nil {
		return nil
	}
	return errors.New(e.Plain())
}
func (n *NodeRunState) UnmarshalJSON(raw []byte) error {
	v, e := decodeStateDTO(raw, "NodeRunState", "plain")
	if e != nil {
		return statePlainError(e)
	}
	*n = v.(NodeRunState)
	return nil
}
func (c *WorkflowCheckpoint) UnmarshalJSON(raw []byte) error {
	v, e := decodeStateDTO(raw, "WorkflowCheckpoint", "plain")
	if e != nil {
		return statePlainError(e)
	}
	*c = v.(WorkflowCheckpoint)
	return nil
}
func (n *NodeActivity) UnmarshalJSON(raw []byte) error {
	v, e := decodeStateDTO(raw, "NodeActivity", "plain")
	if e != nil {
		return statePlainError(e)
	}
	*n = v.(NodeActivity)
	return nil
}
func (n *SubagentActivity) UnmarshalJSON(raw []byte) error {
	v, e := decodeStateDTO(raw, "SubagentActivity", "plain")
	if e != nil {
		return statePlainError(e)
	}
	*n = v.(SubagentActivity)
	return nil
}
func (w *Workflow) UnmarshalJSON(raw []byte) error {
	v, e := decodeStateDTO(raw, "Workflow", "plain")
	if e != nil {
		return statePlainError(e)
	}
	*w = v.(Workflow)
	return nil
}
func (w *WorkflowVersion) UnmarshalJSON(raw []byte) error {
	v, e := decodeStateDTO(raw, "WorkflowVersion", "plain")
	if e != nil {
		return statePlainError(e)
	}
	*w = v.(WorkflowVersion)
	return nil
}
func (r *WorkflowRun) UnmarshalJSON(raw []byte) error {
	v, e := decodeStateDTO(raw, "WorkflowRun", "plain")
	if e != nil {
		return statePlainError(e)
	}
	*r = v.(WorkflowRun)
	return nil
}
func (r *ActiveWorkflowRun) UnmarshalJSON(raw []byte) error {
	v, e := decodeStateDTO(raw, "ActiveWorkflowRun", "plain")
	if e != nil {
		return statePlainError(e)
	}
	*r = v.(ActiveWorkflowRun)
	return nil
}
