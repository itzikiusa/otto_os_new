package apiclient

import (
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"reflect"
)

// Overview mirrors otto-core/src/api/api_client.rs.
type Overview struct {
	Collections  []OverviewCollection  `json:"collections"`
	Requests     []OverviewRequest     `json:"requests"`
	Environments []OverviewEnvironment `json:"environments"`
	Automations  []OverviewAutomation  `json:"automations"`
}

func (v *Overview) UnmarshalJSON(data []byte) error {
	type wire Overview
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["collections"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field collections")
	}
	if raw, ok := fields["requests"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field requests")
	}
	if raw, ok := fields["environments"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field environments")
	}
	if raw, ok := fields["automations"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field automations")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = Overview(next)
	return nil
}
func (v Overview) MarshalJSON() ([]byte, error) {
	type wire Overview
	next := wire(v)
	if next.Collections == nil {
		next.Collections = []OverviewCollection{}
	}
	if next.Requests == nil {
		next.Requests = []OverviewRequest{}
	}
	if next.Environments == nil {
		next.Environments = []OverviewEnvironment{}
	}
	if next.Automations == nil {
		next.Automations = []OverviewAutomation{}
	}
	return json.Marshal(next)
}

// OverviewCollection mirrors otto-core/src/api/api_client.rs.
type OverviewCollection struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	ParentID *string `json:"parent_id"`
}

func (v *OverviewCollection) UnmarshalJSON(data []byte) error {
	type wire OverviewCollection
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field id")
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
	*v = OverviewCollection(next)
	return nil
}

// OverviewRequest mirrors otto-core/src/api/api_client.rs.
type OverviewRequest struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Method        string          `json:"method"`
	URL           string          `json:"url"`
	CollectionID  *string         `json:"collection_id"`
	AuthType      string          `json:"auth_type"`
	HasSSH        bool            `json:"has_ssh"`
	AgentAuthored bool            `json:"agent_authored"`
	UpdatedAt     chronotime.Time `json:"updated_at"`
	Position      int64           `json:"position"`
}

func (v *OverviewRequest) UnmarshalJSON(data []byte) error {
	type wire OverviewRequest
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field id")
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
	if raw, ok := fields["auth_type"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field auth_type")
	}
	if raw, ok := fields["has_ssh"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field has_ssh")
	}
	if raw, ok := fields["agent_authored"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field agent_authored")
	}
	if raw, ok := fields["updated_at"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field updated_at")
	}
	if raw, ok := fields["position"]; ok && string(raw) == "null" {
		return fmt.Errorf("null field position")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = OverviewRequest(next)
	return nil
}

// OverviewEnvironment mirrors otto-core/src/api/api_client.rs.
type OverviewEnvironment struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	IsActive   bool     `json:"is_active"`
	Variables  any      `json:"variables"`
	SecretKeys []string `json:"secret_keys"`
}

func (v *OverviewEnvironment) UnmarshalJSON(data []byte) error {
	type wire OverviewEnvironment
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field id")
	}
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	if raw, ok := fields["is_active"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field is_active")
	}
	if _, ok := fields["variables"]; !ok {
		return fmt.Errorf("missing or null field variables")
	}
	if raw, ok := fields["secret_keys"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field secret_keys")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = OverviewEnvironment(next)
	return nil
}
func (v OverviewEnvironment) MarshalJSON() ([]byte, error) {
	type wire OverviewEnvironment
	next := wire(v)
	if next.SecretKeys == nil {
		next.SecretKeys = []string{}
	}
	return json.Marshal(next)
}

// OverviewAutomation mirrors otto-core/src/api/api_client.rs.
type OverviewAutomation struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Steps uint64 `json:"steps"`
}

func (v *OverviewAutomation) UnmarshalJSON(data []byte) error {
	type wire OverviewAutomation
	next := wire{}
	fields, err := decodeWireFields(data, reflect.TypeOf(next))
	if err != nil {
		return err
	}
	if raw, ok := fields["id"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field id")
	}
	if raw, ok := fields["name"]; !ok || string(raw) == "null" {
		return fmt.Errorf("missing or null field name")
	}
	if _, ok := fields["steps"]; !ok {
		return fmt.Errorf("missing or null field steps")
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := decodeWireValue(filtered, &next); err != nil {
		return err
	}
	*v = OverviewAutomation(next)
	return nil
}
