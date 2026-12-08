package workflows

import (
	"encoding/json"
	"otto/internal/serdejson"
)

type CreateRequest struct {
	Name         string  `json:"name"`
	Description  *string `json:"description"`
	Instructions *string `json:"instructions"`
	Graph        *Graph  `json:"graph"`
}
type UpdateRequest struct {
	Name            *string `json:"name"`
	Description     *string `json:"description"`
	Instructions    *string `json:"instructions"`
	Graph           *Graph  `json:"graph"`
	OnRestart       *string `json:"on_restart"`
	ExpectedVersion *int64  `json:"expected_version"`
}
type RunRequest struct {
	Input           json.RawMessage `json:"input"`
	StartNode       *string         `json:"start_node"`
	OnlyNode        bool            `json:"only_node"`
	ReviewMode      *string         `json:"review_mode"`
	ExpectedVersion *int64          `json:"expected_version"`
}
type SteerRequest struct {
	Note string `json:"note"`
}
type ResumeExtend struct {
	Iterations *uint32 `json:"iterations"`
	ActiveS    *uint64 `json:"active_s"`
}

type ResumeRequest struct {
	Extend *ResumeExtend `json:"extend"`
}

type RetryNodeRequest struct {
	NodeID            string `json:"node_id"`
	IncludeDownstream bool   `json:"include_downstream"`
}
type GenerateRequest struct {
	Description string  `json:"description"`
	Name        *string `json:"name"`
}
type FromTemplateRequest struct {
	TemplateID string  `json:"template_id"`
	Name       *string `json:"name"`
}
type RestoreRequest struct {
	Note            *string `json:"note"`
	ExpectedVersion *int64  `json:"expected_version"`
}
type ConvertTaskRequest struct {
	DisableTask bool `json:"disable_task"`
}
type ValidateRequest struct {
	Graph *Graph `json:"graph"`
}
type CreateTriggerRequest struct {
	Kind    string          `json:"kind"`
	Spec    json.RawMessage `json:"spec"`
	Enabled bool            `json:"enabled"`
}
type UpdateTriggerRequest struct {
	Spec    json.RawMessage `json:"spec"`
	Enabled *bool           `json:"enabled"`
}
type ApprovalRequest struct {
	ExpectedDetailVersion *string `json:"expected_detail_version"`
	NodeID                string  `json:"node_id"`
	Approved              bool    `json:"approved"`
	Note                  *string `json:"note"`
}

func optionalString(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Nullable: true, Default: true}
}
func requiredString(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: true}
}
func optionalGraph() serdejson.Field {
	return serdejson.Field{Name: "graph", Kind: serdejson.Struct, Schema: &graphSchema, Nullable: true, Default: true}
}
func boolDefault(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Bool, Default: true}
}
func typed[T any](raw []byte, name string, fields []serdejson.Field, initial T) (T, *serdejson.Error) {
	e := assign(raw, serdejson.Schema{Name: name, Fields: fields}, &initial)
	return initial, e
}
func optionValue(raw json.RawMessage) json.RawMessage {
	if string(raw) == "null" {
		return nil
	}
	return raw
}
func ParseCreateRequest(raw []byte) (CreateRequest, *serdejson.Error) {
	return typed(raw, "CreateWorkflowReq", []serdejson.Field{requiredString("name"), optionalString("description"), optionalString("instructions"), optionalGraph()}, CreateRequest{})
}
func ParseUpdateRequest(raw []byte) (UpdateRequest, *serdejson.Error) {
	return typed(raw, "UpdateWorkflowReq", []serdejson.Field{
		optionalString("name"), optionalString("description"), optionalString("instructions"),
		optionalGraph(), optionalString("on_restart"),
		{Name: "expected_version", Kind: serdejson.Int64, Nullable: true, Default: true},
	}, UpdateRequest{})
}
func ParseRunRequest(raw []byte) (RunRequest, *serdejson.Error) {
	out, e := typed(raw, "RunWorkflowReq", []serdejson.Field{
		{Name: "input", Kind: serdejson.Value, Nullable: true, Default: true},
		optionalString("start_node"), boolDefault("only_node"), optionalString("review_mode"),
		{Name: "expected_version", Kind: serdejson.Int64, Nullable: true, Default: true},
	}, RunRequest{})
	out.Input = optionValue(out.Input)
	return out, e
}
func ParseResumeRequest(raw []byte) (ResumeRequest, *serdejson.Error) {
	extend := serdejson.Schema{Name: "ExtendReq", Fields: []serdejson.Field{
		{Name: "iterations", Kind: serdejson.Uint32, Nullable: true, Default: true},
		{Name: "active_s", Kind: serdejson.Uint64, Nullable: true, Default: true},
	}}
	return typed(raw, "ResumeReq", []serdejson.Field{
		{Name: "extend", Kind: serdejson.Struct, Schema: &extend, Nullable: true, Default: true},
	}, ResumeRequest{})
}

func ParseSteerRequest(raw []byte) (SteerRequest, *serdejson.Error) {
	return typed(raw, "SteerReq", []serdejson.Field{requiredString("note")}, SteerRequest{})
}
func ParseRetryNodeRequest(raw []byte) (RetryNodeRequest, *serdejson.Error) {
	return typed(raw, "RetryRunNodeReq", []serdejson.Field{requiredString("node_id"), boolDefault("include_downstream")}, RetryNodeRequest{})
}
func ParseGenerateRequest(raw []byte) (GenerateRequest, *serdejson.Error) {
	return typed(raw, "GenerateReq", []serdejson.Field{requiredString("description"), optionalString("name")}, GenerateRequest{})
}
func ParseFromTemplateRequest(raw []byte) (FromTemplateRequest, *serdejson.Error) {
	return typed(raw, "FromTemplateReq", []serdejson.Field{requiredString("template_id"), optionalString("name")}, FromTemplateRequest{})
}
func ParseRestoreRequest(raw []byte) (RestoreRequest, *serdejson.Error) {
	return typed(raw, "RestoreVersionReq", []serdejson.Field{
		optionalString("note"),
		{Name: "expected_version", Kind: serdejson.Int64, Nullable: true, Default: true},
	}, RestoreRequest{})
}
func ParseConvertTaskRequest(raw []byte) (ConvertTaskRequest, *serdejson.Error) {
	return typed(raw, "ConvertTaskReq", []serdejson.Field{boolDefault("disable_task")}, ConvertTaskRequest{})
}
func ParseValidateRequest(raw []byte) (ValidateRequest, *serdejson.Error) {
	graph := optionalGraph()
	graph.Default = false
	return typed(raw, "ValidateGraphReq", []serdejson.Field{graph}, ValidateRequest{})
}
func ParseCreateTriggerRequest(raw []byte) (CreateTriggerRequest, *serdejson.Error) {
	return typed(raw, "CreateTriggerReq", []serdejson.Field{requiredString("kind"), {Name: "spec", Kind: serdejson.Value, Default: true}, boolDefault("enabled")}, CreateTriggerRequest{Spec: json.RawMessage("null"), Enabled: true})
}
func ParseUpdateTriggerRequest(raw []byte) (UpdateTriggerRequest, *serdejson.Error) {
	out, e := typed(raw, "UpdateTriggerReq", []serdejson.Field{{Name: "spec", Kind: serdejson.Value, Nullable: true}, {Name: "enabled", Kind: serdejson.Bool, Nullable: true}}, UpdateTriggerRequest{})
	out.Spec = optionValue(out.Spec)
	return out, e
}
func ParseApprovalRequest(raw []byte) (ApprovalRequest, *serdejson.Error) {
	return typed(raw, "ApproveRunReq", []serdejson.Field{optionalString("expected_detail_version"), requiredString("node_id"), {Name: "approved", Kind: serdejson.Bool, Required: true}, optionalString("note")}, ApprovalRequest{})
}
func ParseRunScope(raw []byte) (RunScope, *serdejson.Error) {
	return typed(raw, "RunScope", []serdejson.Field{boolDefault("continue_unfinished"), optionalString("start_node"), boolDefault("only_node"), boolDefault("adopt_start")}, RunScope{})
}
