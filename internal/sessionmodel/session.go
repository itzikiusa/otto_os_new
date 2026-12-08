// Package sessionmodel is the shared session-domain leaf used by persistence and event payloads.
package sessionmodel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
)

// Kind mirrors domain::SessionKind.
type Kind string

const (
	Agent      Kind = "agent"
	Connection Kind = "connection"
)

func (v Kind) valid() bool {
	switch v {
	case Agent, Connection:
		return true
	}
	return false
}
func (v Kind) MarshalJSON() ([]byte, error) {
	if !v.valid() {
		return nil, fmt.Errorf("invalid SessionKind %q", v)
	}
	return json.Marshal(string(v))
}
func (v *Kind) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	value := Kind(text)
	if !value.valid() {
		return fmt.Errorf("invalid SessionKind %q", text)
	}
	*v = value
	return nil
}

// Status mirrors domain::SessionStatus.
type Status string

const (
	Running       Status = "running"
	Working       Status = "working"
	Idle          Status = "idle"
	Exited        Status = "exited"
	Reconnectable Status = "reconnectable"
)

func (v Status) valid() bool {
	switch v {
	case Running, Working, Idle, Exited, Reconnectable:
		return true
	}
	return false
}
func (v Status) MarshalJSON() ([]byte, error) {
	if !v.valid() {
		return nil, fmt.Errorf("invalid SessionState %q", v)
	}
	return json.Marshal(string(v))
}
func (v *Status) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	value := Status(text)
	if !value.valid() {
		return fmt.Errorf("invalid SessionState %q", text)
	}
	*v = value
	return nil
}

// Session mirrors domain::Session for event payloads.
type Session struct {
	ID                string          `json:"id"`
	WorkspaceID       string          `json:"workspace_id"`
	Kind              Kind            `json:"kind"`
	Provider          string          `json:"provider"`
	Title             string          `json:"title"`
	Status            Status          `json:"status"`
	CWD               string          `json:"cwd"`
	ProviderSessionID *string         `json:"provider_session_id"`
	ConnectionID      *string         `json:"connection_id"`
	CreatedBy         string          `json:"created_by"`
	CreatedAt         chronotime.Time `json:"created_at"`
	LastActiveAt      chronotime.Time `json:"last_active_at"`
	Archived          bool            `json:"archived"`
	Meta              json.RawMessage `json:"meta"`
}

func (e Session) Clone() Session {
	e.ProviderSessionID = clonePointer(e.ProviderSessionID)
	e.ConnectionID = clonePointer(e.ConnectionID)
	e.Meta = cloneRaw(e.Meta)
	return e
}
func (e *Session) UnmarshalJSON(raw []byte) error {
	type payload Session
	value := payload{}
	if err := decodeRecord(raw, &value, []string{"id", "workspace_id", "kind", "provider", "title", "status", "cwd", "created_by", "created_at", "last_active_at", "archived", "meta"}, []string{"id", "workspace_id", "kind", "provider", "title", "status", "cwd", "created_by", "created_at", "last_active_at", "archived"}); err != nil {
		return err
	}
	*e = Session(value)
	return nil
}

func clonePointer[T any](v *T) *T {
	if v == nil {
		return nil
	}
	copy := *v
	return &copy
}
func cloneRaw(v json.RawMessage) json.RawMessage { return append(json.RawMessage(nil), v...) }
func decodeRecord(raw []byte, target any, required, nonNull []string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("expected event object")
	}
	for _, name := range required {
		if _, ok := fields[name]; !ok {
			return fmt.Errorf("missing required field %q", name)
		}
	}
	for _, name := range nonNull {
		if raw, ok := fields[name]; ok && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("field %q cannot be null", name)
		}
	}
	return json.Unmarshal(raw, target)
}
func ParseKind(raw string) (Kind, bool)     { value := Kind(raw); return value, value.valid() }
func ParseStatus(raw string) (Status, bool) { value := Status(raw); return value, value.valid() }
