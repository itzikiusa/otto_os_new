// Package apiclient ports source API-client engines without a server framework.
package apiclient

import (
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"reflect"
)

// Collection mirrors otto-core/src/domain.rs.
type Collection struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	Name        string          `json:"name"`
	ParentID    *string         `json:"parent_id"`
	Position    int64           `json:"position"`
	CreatedAt   chronotime.Time `json:"created_at"`
}

func (v *Collection) UnmarshalJSON(data []byte) error {
	type wire Collection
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
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	if raw, ok := fields["position"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field position")
	}
	if raw, ok := fields["created_at"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field created_at")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = Collection(next)
	return nil
}

// Request mirrors otto-core/src/domain.rs.
type Request struct {
	valueOrder      requestValueOrder
	ID              string          `json:"id"`
	WorkspaceID     string          `json:"workspace_id"`
	CollectionID    *string         `json:"collection_id"`
	Name            string          `json:"name"`
	Method          string          `json:"method"`
	URL             string          `json:"url"`
	Headers         any             `json:"headers"`
	Query           any             `json:"query"`
	BodyMode        string          `json:"body_mode"`
	Body            string          `json:"body"`
	Auth            any             `json:"auth"`
	SSHConnectionID *string         `json:"ssh_connection_id"`
	Extras          any             `json:"extras"`
	Position        int64           `json:"position"`
	CreatedAt       chronotime.Time `json:"created_at"`
	UpdatedAt       chronotime.Time `json:"updated_at"`
}

func (v *Request) UnmarshalJSON(data []byte) error {
	type wire Request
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
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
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
	if raw, ok := fields["position"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field position")
	}
	if raw, ok := fields["created_at"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field created_at")
	}
	if raw, ok := fields["updated_at"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field updated_at")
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
	*v = Request(next)
	return nil
}

// Environment mirrors otto-core/src/domain.rs.
type Environment struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	Name        string          `json:"name"`
	Variables   any             `json:"variables"`
	SecretKeys  []string        `json:"secret_keys"`
	IsActive    bool            `json:"is_active"`
	CreatedAt   chronotime.Time `json:"created_at"`
}

func (v *Environment) UnmarshalJSON(data []byte) error {
	type wire Environment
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
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	if _, ok := fields["variables"]; !ok {
		return fmt.Errorf("missing or null field variables")
	}
	if raw, ok := fields["secret_keys"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field secret_keys")
	}
	if raw, ok := fields["is_active"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field is_active")
	}
	if raw, ok := fields["created_at"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field created_at")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = Environment(next)
	return nil
}
func (v Environment) MarshalJSON() ([]byte, error) {
	type wire Environment
	next := wire(v)
	if next.SecretKeys == nil {
		next.SecretKeys = []string{}
	}
	return json.Marshal(next)
}

// HistoryEntry mirrors otto-core/src/domain.rs.
type HistoryEntry struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	Method      string          `json:"method"`
	URL         string          `json:"url"`
	Status      *int64          `json:"status"`
	DurationMS  *int64          `json:"duration_ms"`
	Request     any             `json:"request"`
	Response    any             `json:"response"`
	ExecutedAt  chronotime.Time `json:"executed_at"`
}

func (v *HistoryEntry) UnmarshalJSON(data []byte) error {
	type wire HistoryEntry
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
	if raw, ok := fields["method"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field method")
	}
	if raw, ok := fields["url"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field url")
	}
	if _, ok := fields["request"]; !ok {
		return fmt.Errorf("missing or null field request")
	}
	if _, ok := fields["response"]; !ok {
		return fmt.Errorf("missing or null field response")
	}
	if raw, ok := fields["executed_at"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field executed_at")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = HistoryEntry(next)
	return nil
}

// HistorySummary mirrors otto-core/src/domain.rs.
type HistorySummary struct {
	ID          string               `json:"id"`
	WorkspaceID string               `json:"workspace_id"`
	Method      string               `json:"method"`
	URL         string               `json:"url"`
	Status      *int64               `json:"status"`
	DurationMS  *int64               `json:"duration_ms"`
	ExecutedAt  chronotime.Time      `json:"executed_at"`
	RequestID   *string              `json:"request_id"`
	Source      HistorySourceSummary `json:"source"`
}

func (v *HistorySummary) UnmarshalJSON(data []byte) error {
	type wire HistorySummary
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
	if raw, ok := fields["method"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field method")
	}
	if raw, ok := fields["url"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field url")
	}
	if raw, ok := fields["executed_at"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field executed_at")
	}
	if raw, ok := fields["source"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field source")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = HistorySummary(next)
	return nil
}

// HistorySourceSummary mirrors otto-core/src/domain.rs.
type HistorySourceSummary struct {
	Kind      string  `json:"kind"`
	SessionID *string `json:"session_id"`
	Via       *string `json:"via"`
}

func (v *HistorySourceSummary) UnmarshalJSON(data []byte) error {
	type wire HistorySourceSummary
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["kind"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field kind")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = HistorySourceSummary(next)
	return nil
}

// Automation mirrors otto-core/src/domain.rs.
type Automation struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	Name        string          `json:"name"`
	Steps       any             `json:"steps"`
	CreatedAt   chronotime.Time `json:"created_at"`
}

func (v *Automation) UnmarshalJSON(data []byte) error {
	type wire Automation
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
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	if _, ok := fields["steps"]; !ok {
		return fmt.Errorf("missing or null field steps")
	}
	if raw, ok := fields["created_at"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field created_at")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = Automation(next)
	return nil
}
