package apiclient

import (
	"encoding/json"
	"fmt"
	"reflect"
)

// Response mirrors otto-core/src/api/api_client.rs.
type Response struct {
	Status      uint16      `json:"status"`
	StatusText  string      `json:"status_text"`
	Headers     any         `json:"headers"`
	Body        string      `json:"body"`
	BodyBase64  string      `json:"body_base64"`
	BodyID      *string     `json:"body_id,omitempty"`
	Truncated   bool        `json:"truncated"`
	TooLarge    bool        `json:"too_large"`
	DurationMS  int64       `json:"duration_ms"`
	SizeBytes   int64       `json:"size_bytes"`
	ContentType *string     `json:"content_type"`
	Trace       []TraceStep `json:"trace"`
}

func (v *Response) UnmarshalJSON(data []byte) error {
	type wire Response
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["status"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field status")
	}
	if raw, ok := fields["status_text"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field status_text")
	}
	if _, ok := fields["headers"]; !ok {
		return fmt.Errorf("missing or null field headers")
	}
	if raw, ok := fields["body"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field body")
	}
	if raw, ok := fields["body_base64"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field body_base64")
	}
	if raw, ok := fields["truncated"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field truncated")
	}
	if raw, ok := fields["too_large"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field too_large")
	}
	if raw, ok := fields["duration_ms"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field duration_ms")
	}
	if raw, ok := fields["size_bytes"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field size_bytes")
	}
	if raw, ok := fields["trace"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field trace")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = Response(next)
	return nil
}
func (v Response) MarshalJSON() ([]byte, error) {
	type wire Response
	next := wire(v)
	if next.Trace == nil {
		next.Trace = []TraceStep{}
	}
	return json.Marshal(next)
}

// TraceStep mirrors otto-core/src/api/api_client.rs.
type TraceStep struct {
	Label  string `json:"label"`
	Detail string `json:"detail"`
	MS     *int64 `json:"ms"`
	Level  string `json:"level"`
}

func (v *TraceStep) UnmarshalJSON(data []byte) error {
	type wire TraceStep
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["label"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field label")
	}
	if raw, ok := fields["detail"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field detail")
	}
	if raw, ok := fields["level"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field level")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = TraceStep(next)
	return nil
}

// ParsedCurl mirrors otto-core/src/api/api_client.rs.
type ParsedCurl struct {
	Method   string `json:"method"`
	URL      string `json:"url"`
	Headers  any    `json:"headers"`
	Query    any    `json:"query"`
	BodyMode string `json:"body_mode"`
	Body     string `json:"body"`
	Auth     any    `json:"auth"`
}

func (v *ParsedCurl) UnmarshalJSON(data []byte) error {
	type wire ParsedCurl
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["method"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field method")
	}
	if raw, ok := fields["url"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field url")
	}
	if _, ok := fields["headers"]; !ok {
		return fmt.Errorf("missing or null field headers")
	}
	if _, ok := fields["query"]; !ok {
		return fmt.Errorf("missing or null field query")
	}
	if raw, ok := fields["body_mode"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field body_mode")
	}
	if raw, ok := fields["body"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field body")
	}
	if _, ok := fields["auth"]; !ok {
		return fmt.Errorf("missing or null field auth")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = ParsedCurl(next)
	return nil
}

// RunStepResult mirrors otto-core/src/api/api_client.rs.
type RunStepResult struct {
	RequestID  string  `json:"request_id"`
	Name       string  `json:"name"`
	Status     *uint16 `json:"status"`
	DurationMS int64   `json:"duration_ms"`
	OK         bool    `json:"ok"`
	Assertions any     `json:"assertions"`
	Error      *string `json:"error"`
}

func (v *RunStepResult) UnmarshalJSON(data []byte) error {
	type wire RunStepResult
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["request_id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field request_id")
	}
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	if raw, ok := fields["duration_ms"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field duration_ms")
	}
	if raw, ok := fields["ok"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field ok")
	}
	if _, ok := fields["assertions"]; !ok {
		return fmt.Errorf("missing or null field assertions")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = RunStepResult(next)
	return nil
}

// RunResult mirrors otto-core/src/api/api_client.rs.
type RunResult struct {
	AutomationID string          `json:"automation_id"`
	Steps        []RunStepResult `json:"steps"`
	Passed       bool            `json:"passed"`
}

func (v *RunResult) UnmarshalJSON(data []byte) error {
	type wire RunResult
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["automation_id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field automation_id")
	}
	if _, ok := fields["steps"]; !ok {
		return fmt.Errorf("missing or null field steps")
	}
	if raw, ok := fields["passed"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field passed")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = RunResult(next)
	return nil
}
func (v RunResult) MarshalJSON() ([]byte, error) {
	type wire RunResult
	next := wire(v)
	if next.Steps == nil {
		next.Steps = []RunStepResult{}
	}
	return json.Marshal(next)
}

// AutomationRun mirrors otto-core/src/api/api_client.rs.
type AutomationRun struct {
	ID            string    `json:"id"`
	WorkspaceID   string    `json:"workspace_id"`
	AutomationID  string    `json:"automation_id"`
	EnvironmentID *string   `json:"environment_id"`
	CreatedBy     string    `json:"created_by"`
	Status        string    `json:"status"`
	CreatedAt     string    `json:"created_at"`
	FinishedAt    *string   `json:"finished_at"`
	StopOnFailure bool      `json:"stop_on_failure"`
	DatasetRows   uint64    `json:"dataset_rows"`
	Snapshot      any       `json:"snapshot"`
	Report        RunResult `json:"report"`
	ResultRows    []uint64  `json:"result_rows"`
	ResultIDs     []string  `json:"result_ids"`
	Error         *string   `json:"error"`
	StepsTotal    *uint64   `json:"steps_total,omitempty"`
	StepsPassed   *uint64   `json:"steps_passed,omitempty"`
}

func (v *AutomationRun) UnmarshalJSON(data []byte) error {
	type wire AutomationRun
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field id")
	}
	if raw, ok := fields["workspace_id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field workspace_id")
	}
	if raw, ok := fields["automation_id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field automation_id")
	}
	if raw, ok := fields["created_by"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field created_by")
	}
	if raw, ok := fields["status"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field status")
	}
	if raw, ok := fields["created_at"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field created_at")
	}
	if raw, ok := fields["stop_on_failure"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field stop_on_failure")
	}
	if raw, ok := fields["dataset_rows"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field dataset_rows")
	}
	if _, ok := fields["snapshot"]; !ok {
		return fmt.Errorf("missing or null field snapshot")
	}
	if raw, ok := fields["report"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field report")
	}
	if raw, ok := fields["result_rows"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field result_rows")
	}
	if raw, ok := fields["result_ids"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field result_ids")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = AutomationRun(next)
	return nil
}
func (v AutomationRun) MarshalJSON() ([]byte, error) {
	type wire AutomationRun
	next := wire(v)
	if next.ResultRows == nil {
		next.ResultRows = []uint64{}
	}
	if next.ResultIDs == nil {
		next.ResultIDs = []string{}
	}
	return json.Marshal(next)
}

// ResolvedRequest mirrors otto-core/src/api/api_client.rs.
type ResolvedRequest struct {
	Method        string   `json:"method"`
	URL           string   `json:"url"`
	EnvironmentID *string  `json:"environment_id"`
	Environment   *string  `json:"environment"`
	SecretsUsed   []string `json:"secrets_used"`
}

func (v *ResolvedRequest) UnmarshalJSON(data []byte) error {
	type wire ResolvedRequest
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["method"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field method")
	}
	if raw, ok := fields["url"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field url")
	}
	if raw, ok := fields["secrets_used"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field secrets_used")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = ResolvedRequest(next)
	return nil
}
func (v ResolvedRequest) MarshalJSON() ([]byte, error) {
	type wire ResolvedRequest
	next := wire(v)
	if next.SecretsUsed == nil {
		next.SecretsUsed = []string{}
	}
	return json.Marshal(next)
}

// RunSavedRequestResp mirrors otto-core/src/api/api_client.rs.
type RunSavedRequestResp struct {
	HistoryID   string          `json:"history_id"`
	RequestID   string          `json:"request_id"`
	Name        string          `json:"name"`
	Response    Response        `json:"response"`
	Resolved    ResolvedRequest `json:"resolved"`
	JWTClaims   any             `json:"jwt_claims"`
	Warnings    []string        `json:"warnings"`
	ScriptTests any             `json:"script_tests"`
}

func (v *RunSavedRequestResp) UnmarshalJSON(data []byte) error {
	type wire RunSavedRequestResp
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["history_id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field history_id")
	}
	if raw, ok := fields["request_id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field request_id")
	}
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	if _, ok := fields["response"]; !ok {
		return fmt.Errorf("missing or null field response")
	}
	if raw, ok := fields["resolved"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field resolved")
	}
	if raw, ok := fields["warnings"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field warnings")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = RunSavedRequestResp(next)
	return nil
}
func (v RunSavedRequestResp) MarshalJSON() ([]byte, error) {
	type wire RunSavedRequestResp
	next := wire(v)
	if next.Warnings == nil {
		next.Warnings = []string{}
	}
	return json.Marshal(next)
}
