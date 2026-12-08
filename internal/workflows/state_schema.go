package workflows

import (
	"bytes"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"slices"
	"strings"
)

const chronoExpectation = "an RFC 3339 formatted date and time string"

func chronoDecode(raw []byte) (int, *serdejson.Error) {
	_, n, e := serdejson.DecodeFieldPrefix(raw, serdejson.Field{Kind: serdejson.String, Validate: func(raw json.RawMessage) error {
		var text string
		if err := json.Unmarshal(bytes.TrimSpace(raw), &text); err != nil {
			return err
		}
		_, err := chronotime.ParseSerdeDateTime(text)
		return err
	}})
	if e != nil && e.Category == serdejson.Data && strings.HasSuffix(e.Message, ", expected a string") {
		copy := *e
		copy.Message = strings.TrimSuffix(copy.Message, "a string") + chronoExpectation
		e = &copy
	}
	return n, e
}
func stateDate(name string, optional, defaulted bool) serdejson.Field {
	return serdejson.Field{Name: name, Required: !optional, Nullable: optional, Default: defaulted, Decode: chronoDecode}
}
func stateString(name string, required, defaulted bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: required, Default: defaulted}
}
func stateOption(name string, kind serdejson.Kind, defaulted bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Nullable: true, Default: defaulted}
}
func stateEnum(name string, node bool) serdejson.Field {
	variants := []string{"pending", "running", "success", "error", "canceled"}
	if node {
		variants = []string{"pending", "running", "success", "error", "skipped"}
	}
	return serdejson.Field{Name: name, Kind: serdejson.Enum, Variants: variants, Required: true}
}
func stateArray(name string, element serdejson.Field, defaulted bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Array, Element: &element, Default: defaulted, Required: !defaulted}
}

var subagentActivitySchema = serdejson.Schema{Name: "SubagentActivity", Fields: []serdejson.Field{requiredString("id"), requiredString("description"), requiredString("status"), stateDate("started_at", true, true), stateDate("finished_at", true, true)}}
var nodeActivitySchema = serdejson.Schema{Name: "NodeActivity", Fields: []serdejson.Field{requiredString("phase"), stateDate("updated_at", false, false), stateDate("last_progress_at", true, true), {Name: "pending_tasks", Kind: serdejson.Uint32, Required: true}, stateArray("subagents", serdejson.Field{Kind: serdejson.Struct, Schema: &subagentActivitySchema}, true), optionalString("hold_reason")}}
var nodeStateSequenceFields = []serdejson.Field{requiredString("node_id"), stateEnum("status", true), stateOption("output", serdejson.Value, true), optionalString("error"), stateArray("logs", serdejson.Field{Kind: serdejson.String}, true), stateDate("started_at", true, true), stateOption("duration_ms", serdejson.Uint64, true), stateOption("attempts", serdejson.Uint32, true), stateArray("sessions", serdejson.Field{Kind: serdejson.String}, true), stateArray("review_ids", serdejson.Field{Kind: serdejson.String}, true), {Name: "activity", Kind: serdejson.Struct, Schema: &nodeActivitySchema, Nullable: true, Default: true}}
var humanEntrySchema = serdejson.Schema{Name: "HumanEntry", Fields: []serdejson.Field{
	requiredString("kind"), optionalString("ask"), requiredString("text"),
	stateOption("met", serdejson.Bool, true), optionalString("revision"), stateOption("iteration", serdejson.Uint32, true),
	requiredString("by"), stateDate("at", false, false),
}}
var nodeStateSchema = serdejson.Schema{
	Name:           "NodeRunState",
	Fields:         append(slices.Clone(nodeStateSequenceFields), stateOption("thread", serdejson.Value, true), stateArray("human_log", serdejson.Field{Kind: serdejson.Struct, Schema: &humanEntrySchema}, true)),
	SequenceFields: nodeStateSequenceFields,
}
var checkpointStateSchema = serdejson.Schema{Name: "WorkflowCheckpoint", Fields: []serdejson.Field{requiredString("node_id"), requiredString("loop_id"), {Name: "iteration", Kind: serdejson.Uint64, Required: true}, {Name: "step_index", Kind: serdejson.Usize, Required: true}, requiredString("kind"), requiredString("name"), stateEnum("status", true), {Name: "attempts", Kind: serdejson.Uint32, Required: true}, {Name: "input", Kind: serdejson.Value, Required: true}, stateOption("output", serdejson.Value, false), stateOption("error", serdejson.String, false), stateArray("logs", serdejson.Field{Kind: serdejson.String}, true), stateDate("updated_at", false, false)}}
var workflowStateSchema = serdejson.Schema{Name: "Workflow", Fields: []serdejson.Field{requiredString("id"), requiredString("workspace_id"), requiredString("name"), requiredString("description"), stateString("instructions", false, true), {Name: "graph", Kind: serdejson.Struct, Schema: &graphSchema, Required: true}, requiredString("created_by"), stateDate("created_at", false, false), stateDate("updated_at", false, false), {Name: "version", Kind: serdejson.Int64, Default: true}, stateString("on_restart", false, true)}}
var versionStateSchema = serdejson.Schema{Name: "WorkflowVersion", Fields: []serdejson.Field{requiredString("id"), requiredString("workflow_id"), {Name: "version", Kind: serdejson.Int64, Required: true}, requiredString("name"), requiredString("description"), stateString("instructions", false, true), {Name: "graph", Kind: serdejson.Struct, Schema: &graphSchema, Required: true}, stateString("note", false, true), stateString("on_restart", false, true), requiredString("created_by"), stateDate("created_at", false, false)}}
var runStateSchema = serdejson.Schema{Name: "WorkflowRun", Fields: []serdejson.Field{requiredString("id"), requiredString("workflow_id"), requiredString("workspace_id"), stateEnum("status", false), {Name: "input", Kind: serdejson.Value, Default: true}, stateArray("nodes", serdejson.Field{Kind: serdejson.Struct, Schema: &nodeStateSchema}, true), stateArray("steering_queued", serdejson.Field{Kind: serdejson.String}, true), stateArray("checkpoints", serdejson.Field{Kind: serdejson.Struct, Schema: &checkpointStateSchema}, true), optionalString("error"), stateDate("started_at", false, false), stateDate("finished_at", true, true), {Name: "rev", Kind: serdejson.Int64, Default: true}, boolDefault("waiting_approval"), optionalString("approval_node_id"), optionalString("approved_by"), optionalString("created_by"), optionalString("approval_note"), stateDate("approved_at", true, true), stateOption("workflow_version", serdejson.Int64, true), optionalString("proof_pack_id"), {Name: "resume_attempts", Kind: serdejson.Int64, Default: true}, optionalString("context_dir"), stateOption("hold", serdejson.Value, true), stateOption("overview", serdejson.Value, true)}}
var activeStateSchema = serdejson.Schema{Name: "ActiveWorkflowRun", Fields: []serdejson.Field{requiredString("run_id"), requiredString("workflow_id"), requiredString("workspace_id"), requiredString("workflow_name"), stateEnum("status", false), stateDate("started_at", false, false), {Name: "nodes_total", Kind: serdejson.Uint32, Required: true}, {Name: "nodes_done", Kind: serdejson.Uint32, Required: true}, boolDefault("waiting_approval"), stateOption("overview", serdejson.Value, true)}}

func stateFields(raw []byte, schema serdejson.Schema, flavor string) (map[string]json.RawMessage, *serdejson.Error) {
	if flavor == "value" {
		v, e := orderedjson.Decode(raw)
		if e != nil {
			if se, ok := e.(*serdejson.Error); ok {
				return nil, se
			}
			return nil, &serdejson.Error{Category: serdejson.Data, Message: e.Error()}
		}
		return serdejson.ParseContentValue(v, schema)
	}
	fields, e := serdejson.Parse(raw, schema)

	return fields, e
}
func stateAssign(raw []byte, schema serdejson.Schema, flavor string, out any) *serdejson.Error {
	fields, e := stateFields(raw, schema, flavor)
	if e != nil {
		return e
	}
	return assignFields(fields, schema, out)
}
func decodeStateDTO(raw []byte, name, flavor string) (any, *serdejson.Error) {
	switch name {
	case "NodeRunState":
		type plain NodeRunState
		v := plain{}
		e := stateAssign(raw, nodeStateSchema, flavor, &v)
		v.Output = optionValue(v.Output)
		v.Thread = optionValue(v.Thread)
		return NodeRunState(v), e
	case "WorkflowCheckpoint":
		type plain WorkflowCheckpoint
		v := plain{}
		e := stateAssign(raw, checkpointStateSchema, flavor, &v)
		v.Output = optionValue(v.Output)
		return WorkflowCheckpoint(v), e
	case "NodeActivity":
		type plain NodeActivity
		v := plain{}
		e := stateAssign(raw, nodeActivitySchema, flavor, &v)
		return NodeActivity(v), e
	case "SubagentActivity":
		type plain SubagentActivity
		v := plain{}
		e := stateAssign(raw, subagentActivitySchema, flavor, &v)
		return SubagentActivity(v), e
	case "Workflow":
		type plain Workflow
		v := plain{Version: 1, OnRestart: "resume"}
		e := stateAssign(raw, workflowStateSchema, flavor, &v)
		return Workflow(v), e
	case "WorkflowVersion":
		type plain WorkflowVersion
		v := plain{OnRestart: "resume"}
		e := stateAssign(raw, versionStateSchema, flavor, &v)
		return WorkflowVersion(v), e
	case "WorkflowRun":
		type plain WorkflowRun
		v := plain{}
		e := stateAssign(raw, runStateSchema, flavor, &v)
		return WorkflowRun(v), e
	case "ActiveWorkflowRun":
		type plain ActiveWorkflowRun
		v := plain{}
		e := stateAssign(raw, activeStateSchema, flavor, &v)
		return ActiveWorkflowRun(v), e
	case "NodeStates":
		field := stateArray("", serdejson.Field{Kind: serdejson.Struct, Schema: &nodeStateSchema}, false)
		var nodes []NodeRunState
		if flavor == "value" {
			v, e := orderedjson.Decode(raw)
			if e != nil {
				return nil, e.(*serdejson.Error)
			}
			fields, typedErr := serdejson.ParseContentValue(map[string]any{"nodes": v}, serdejson.Schema{Name: "ValueArray", Fields: []serdejson.Field{stateArray("nodes", serdejson.Field{Kind: serdejson.Struct, Schema: &nodeStateSchema}, false)}})
			if typedErr != nil {
				return nil, typedErr
			}
			_ = json.Unmarshal(fields["nodes"], &nodes)
		} else {
			_, e := serdejson.ParseField(raw, field)
			if e != nil {

				return nil, e
			}
			_ = json.Unmarshal(raw, &nodes)
		}
		return nodes, nil
	case "DateTime":
		var value chronotime.Time
		if flavor == "value" {
			v, e := orderedjson.Decode(raw)
			if e != nil {
				return nil, e.(*serdejson.Error)
			}
			fields, typedErr := serdejson.ParseContentValue(map[string]any{"time": v}, serdejson.Schema{Name: "TimeValue", Fields: []serdejson.Field{stateDate("time", false, false)}})
			if typedErr != nil {
				return nil, typedErr
			}
			_ = json.Unmarshal(fields["time"], &value)
			return value, nil
		}
		_, e := serdejson.ParseField(raw, stateDate("", false, false))
		if e != nil {

			return nil, e
		}
		_ = json.Unmarshal(bytes.TrimSpace(raw), &value)
		return value, nil
	}
	return nil, &serdejson.Error{Category: serdejson.Data, Message: "unknown workflow state schema"}
}
