package activitymodel

import (
	"encoding/json"
	"otto/internal/chronotime"
)

// TrailEvent mirrors domain::TrailEvent for event payloads.
type TrailEvent struct {
	ID          string           `json:"id"`
	SessionID   string           `json:"session_id"`
	WorkspaceID string           `json:"workspace_id"`
	TS          chronotime.Time  `json:"ts"`
	Source      TrailSource      `json:"source"`
	Kind        TrailKind        `json:"kind"`
	Level       TrailLevel       `json:"level"`
	Summary     string           `json:"summary"`
	Detail      *json.RawMessage `json:"detail"`
}

func (e TrailEvent) Clone() TrailEvent {
	e.Detail = cloneRawPointer(e.Detail)
	return e
}
func (e *TrailEvent) UnmarshalJSON(raw []byte) error {
	type payload TrailEvent
	value := payload{}
	if err := decodeRecord(raw, &value, []string{"id", "session_id", "workspace_id", "ts", "source", "kind", "level", "summary"}, []string{"id", "session_id", "workspace_id", "ts", "source", "kind", "level", "summary"}); err != nil {
		return err
	}
	*e = TrailEvent(value)
	return nil
}

// AgentTask mirrors domain::AgentTask for event payloads.
type AgentTask struct {
	ID           string           `json:"id"`
	SessionID    string           `json:"session_id"`
	WorkspaceID  string           `json:"workspace_id"`
	ExtID        *string          `json:"ext_id"`
	Title        string           `json:"title"`
	Status       TaskStatus       `json:"status"`
	Position     int64            `json:"position"`
	CreatedAt    chronotime.Time  `json:"created_at"`
	UpdatedAt    chronotime.Time  `json:"updated_at"`
	Source       string           `json:"source"`
	Description  *string          `json:"description"`
	NudgePending bool             `json:"nudge_pending"`
	NudgedAt     *chronotime.Time `json:"nudged_at"`
}

func (e AgentTask) Clone() AgentTask {
	e.ExtID = clonePointer(e.ExtID)
	e.Description = clonePointer(e.Description)
	e.NudgedAt = clonePointer(e.NudgedAt)
	return e
}
func (e *AgentTask) UnmarshalJSON(raw []byte) error {
	type payload AgentTask
	value := payload{}
	value.Source = "agent"
	if err := decodeRecord(raw, &value, []string{"id", "session_id", "workspace_id", "title", "status", "position", "created_at", "updated_at"}, []string{"id", "session_id", "workspace_id", "title", "status", "position", "created_at", "updated_at", "source", "nudge_pending"}); err != nil {
		return err
	}
	*e = AgentTask(value)
	return nil
}

type SessionActivitySummary struct {
	SessionID  string           `json:"session_id"`
	Total      int64            `json:"total"`
	Done       int64            `json:"done"`
	InProgress *string          `json:"in_progress"`
	LastTS     *chronotime.Time `json:"last_ts"`
}
