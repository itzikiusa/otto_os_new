package apiclient

import (
	"encoding/json"
	"fmt"
	"reflect"
)

// UpsertCollection mirrors otto-core/src/api/api_client.rs.
type UpsertCollection struct {
	Name     string  `json:"name"`
	ParentID *string `json:"parent_id"`
}

func (v *UpsertCollection) UnmarshalJSON(data []byte) error {
	type wire UpsertCollection
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = UpsertCollection(next)
	return nil
}

// UpsertRequest mirrors otto-core/src/api/api_client.rs.
type UpsertRequest struct {
	valueOrder      requestValueOrder
	CollectionID    *string `json:"collection_id"`
	Name            string  `json:"name"`
	Method          string  `json:"method"`
	URL             string  `json:"url"`
	Headers         any     `json:"headers"`
	Query           any     `json:"query"`
	BodyMode        string  `json:"body_mode"`
	Body            string  `json:"body"`
	Auth            any     `json:"auth"`
	SSHConnectionID *string `json:"ssh_connection_id"`
	Extras          any     `json:"extras"`
}

func (v *UpsertRequest) UnmarshalJSON(data []byte) error {
	type wire UpsertRequest
	next := wire{}
	next.BodyMode = "none"
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	if raw, ok := fields["method"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field method")
	}
	if raw, ok := fields["url"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field url")
	}
	if raw, ok := fields["body_mode"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field body_mode")
	}
	if raw, ok := fields["body"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field body")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	order, err := captureRequestValues(fields)
	if err != nil {
		return err
	}
	next.valueOrder = order
	order.assign(&next.Headers, &next.Query, &next.Auth)
	*v = UpsertRequest(next)
	return nil
}

// UpsertEnvironment mirrors otto-core/src/api/api_client.rs.
type UpsertEnvironment struct {
	Name          string            `json:"name"`
	Variables     any               `json:"variables"`
	SecretKeys    *[]string         `json:"secret_keys"`
	SecretValues  map[string]string `json:"secret_values"`
	SecretRenames map[string]string `json:"secret_renames"`
}

func (v *UpsertEnvironment) UnmarshalJSON(data []byte) error {
	type wire UpsertEnvironment
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	if raw, ok := fields["secret_values"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field secret_values")
	}
	if raw, ok := fields["secret_renames"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field secret_renames")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = UpsertEnvironment(next)
	return nil
}
func (v UpsertEnvironment) MarshalJSON() ([]byte, error) {
	type wire UpsertEnvironment
	next := wire(v)
	if next.SecretValues == nil {
		next.SecretValues = map[string]string{}
	}
	if next.SecretRenames == nil {
		next.SecretRenames = map[string]string{}
	}
	return json.Marshal(next)
}

// ExecuteRequest mirrors otto-core/src/api/api_client.rs.
type ExecuteRequest struct {
	valueOrder      requestValueOrder
	Method          string  `json:"method"`
	URL             string  `json:"url"`
	Headers         any     `json:"headers"`
	Query           any     `json:"query"`
	BodyMode        string  `json:"body_mode"`
	Body            string  `json:"body"`
	Auth            any     `json:"auth"`
	EnvironmentID   *string `json:"environment_id"`
	TimeoutMS       *uint64 `json:"timeout_ms"`
	FollowRedirects *bool   `json:"follow_redirects"`
	VerifySSL       *bool   `json:"verify_ssl"`
	Vars            any     `json:"vars"`
	SSHConnectionID *string `json:"ssh_connection_id"`
	ConfirmNewHost  bool    `json:"confirm_new_host"`
	DebugSessionID  *string `json:"debug_session_id"`
}

func (v *ExecuteRequest) UnmarshalJSON(data []byte) error {
	type wire ExecuteRequest
	next := wire{}
	next.BodyMode = "none"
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
	if raw, ok := fields["body_mode"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field body_mode")
	}
	if raw, ok := fields["body"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field body")
	}
	if raw, ok := fields["confirm_new_host"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field confirm_new_host")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	order, err := captureRequestValues(fields)
	if err != nil {
		return err
	}
	next.valueOrder = order
	order.assign(&next.Headers, &next.Query, &next.Auth)
	*v = ExecuteRequest(next)
	return nil
}

// ImportCurlReq mirrors otto-core/src/api/api_client.rs.
type ImportCurlReq struct {
	Curl string `json:"curl"`
}

func (v *ImportCurlReq) UnmarshalJSON(data []byte) error {
	type wire ImportCurlReq
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["curl"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field curl")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = ImportCurlReq(next)
	return nil
}

// UpsertAutomation mirrors otto-core/src/api/api_client.rs.
type UpsertAutomation struct {
	Name  string `json:"name"`
	Steps any    `json:"steps"`
}

func (v *UpsertAutomation) UnmarshalJSON(data []byte) error {
	type wire UpsertAutomation
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = UpsertAutomation(next)
	return nil
}

// StartApiAutomationRunReq mirrors otto-core/src/api/api_client.rs.
type StartApiAutomationRunReq struct {
	EnvironmentID *string          `json:"environment_id"`
	StopOnFailure bool             `json:"stop_on_failure"`
	Dataset       []map[string]any `json:"dataset"`
}

func (v *StartApiAutomationRunReq) UnmarshalJSON(data []byte) error {
	type wire StartApiAutomationRunReq
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["stop_on_failure"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field stop_on_failure")
	}
	if raw, ok := fields["dataset"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field dataset")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = StartApiAutomationRunReq(next)
	return nil
}
func (v StartApiAutomationRunReq) MarshalJSON() ([]byte, error) {
	type wire StartApiAutomationRunReq
	next := wire(v)
	if next.Dataset == nil {
		next.Dataset = []map[string]any{}
	}
	return json.Marshal(next)
}

// RunSavedRequestReq mirrors otto-core/src/api/api_client.rs.
type RunSavedRequestReq struct {
	EnvironmentID  *string `json:"environment_id"`
	Vars           any     `json:"vars"`
	TimeoutMS      *uint64 `json:"timeout_ms"`
	Confirm        bool    `json:"confirm"`
	ConfirmNewHost bool    `json:"confirm_new_host"`
	Shape          *string `json:"shape"`
	DecodeJWT      *bool   `json:"decode_jwt"`
}

func (v *RunSavedRequestReq) UnmarshalJSON(data []byte) error {
	type wire RunSavedRequestReq
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["confirm"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field confirm")
	}
	if raw, ok := fields["confirm_new_host"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field confirm_new_host")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = RunSavedRequestReq(next)
	return nil
}
