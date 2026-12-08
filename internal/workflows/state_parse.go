package workflows

import "otto/internal/serdejson"

func ParseNodeRunState(raw []byte) (NodeRunState, *serdejson.Error) {
	v, e := decodeStateDTO(raw, "NodeRunState", "path")
	if e != nil {
		return NodeRunState{}, e
	}
	return v.(NodeRunState), nil
}
func ParseNodeRunStates(raw []byte) ([]NodeRunState, *serdejson.Error) {
	v, e := decodeStateDTO(raw, "NodeStates", "path")
	if e != nil {
		return nil, e
	}
	return v.([]NodeRunState), nil
}
func ParseWorkflowCheckpoint(raw []byte) (WorkflowCheckpoint, *serdejson.Error) {
	v, e := decodeStateDTO(raw, "WorkflowCheckpoint", "path")
	if e != nil {
		return WorkflowCheckpoint{}, e
	}
	return v.(WorkflowCheckpoint), nil
}
func ParseWorkflow(raw []byte) (Workflow, *serdejson.Error) {
	v, e := decodeStateDTO(raw, "Workflow", "path")
	if e != nil {
		return Workflow{}, e
	}
	return v.(Workflow), nil
}
func ParseWorkflowRun(raw []byte) (WorkflowRun, *serdejson.Error) {
	v, e := decodeStateDTO(raw, "WorkflowRun", "path")
	if e != nil {
		return WorkflowRun{}, e
	}
	return v.(WorkflowRun), nil
}
