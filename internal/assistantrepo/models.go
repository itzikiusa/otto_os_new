// Package assistantrepo preserves the owner-scoped Assistant persistence edge.
// The service, routing, session driving and memory semantics live above it.
package assistantrepo

import (
	"encoding/json"
	"otto/internal/serdejson"
)

type Thread struct {
	ID             string  `json:"id"`
	OwnerUserID    string  `json:"-"`
	SpaceSlot      *int64  `json:"space_slot"`
	Title          string  `json:"title"`
	Provider       string  `json:"provider"`
	Model          *string `json:"model"`
	AccountID      *string `json:"account_id"`
	RoutePinned    bool    `json:"route_pinned"`
	SessionID      *string `json:"session_id"`
	Incognito      bool    `json:"incognito"`
	FailoverChoice string  `json:"failover_choice"`
	Status         string  `json:"status"`
	LastTurnAt     *string `json:"last_turn_at"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
}
type Attachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
	MIME string `json:"mime"`
	Size int64  `json:"size"`
}
type Turn struct {
	ID          string          `json:"id"`
	ThreadID    string          `json:"thread_id"`
	Role        string          `json:"role"`
	Kind        string          `json:"kind"`
	Text        string          `json:"text"`
	Provider    *string         `json:"provider"`
	Model       *string         `json:"model"`
	RouteReason *string         `json:"route_reason"`
	SessionID   *string         `json:"session_id"`
	Attachments []Attachment    `json:"attachments"`
	Data        json.RawMessage `json:"data"`
	CreatedAt   string          `json:"created_at"`
}
type Task struct {
	ID                string          `json:"id"`
	OwnerUserID       string          `json:"-"`
	ThreadID          *string         `json:"thread_id"`
	Kind              string          `json:"kind"`
	State             string          `json:"state"`
	Title             string          `json:"title"`
	Detail            string          `json:"detail"`
	Origin            string          `json:"origin"`
	RunAt             *string         `json:"run_at"`
	Timezone          string          `json:"timezone"`
	Schedule          json.RawMessage `json:"-"`
	ScheduleID        *string         `json:"schedule_id"`
	AgentID           *string         `json:"agent_id"`
	AgentRunID        *string         `json:"agent_run_id"`
	ThreadExecutionID *string         `json:"-"`
	NeedsYou          json.RawMessage `json:"needs_you"`
	Result            json.RawMessage `json:"result"`
	CreatedAt         string          `json:"created_at"`
	UpdatedAt         string          `json:"updated_at"`
	FinishedAt        *string         `json:"finished_at"`
}
type RoutingRow struct {
	Rules                        json.RawMessage
	AutoFailover, MemoryApproval bool
	Limits                       json.RawMessage
	UpdatedAt                    *string
}
type NewThread struct {
	OwnerUserID, Title, Provider string
	SpaceSlot                    *int64
	Model, AccountID             *string
	RoutePinned, Incognito       bool
}
type NewTurn struct {
	ThreadID, Role, Kind, Text              string
	Provider, Model, RouteReason, SessionID *string
	Attachments                             []Attachment
	Data                                    json.RawMessage
	SourceRef                               *string
}
type NewTask struct {
	OwnerUserID                        string
	ThreadID                           *string
	Kind, State, Title, Detail, Origin string
	RunAt                              *string
	Timezone                           string
	Schedule                           json.RawMessage
	AgentID                            *string
	NeedsYou                           json.RawMessage
	ThreadExecutionID                  *string
}

var taskStates = []string{"queued", "running", "needs_you", "done", "failed", "cancelled"}
var terminalStates = []string{"done", "failed", "cancelled"}

type AgentMatch struct{ AgentID, WorkspaceID string }

func (a *Attachment) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, serdejson.Schema{Name: "AssistantAttachment", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "name", Kind: serdejson.String, Required: true}, {Name: "path", Kind: serdejson.String, Required: true}, {Name: "mime", Kind: serdejson.String, Required: true}, {Name: "size", Kind: serdejson.Int64, Required: true}}})
	if e != nil {
		return e
	}
	var value Attachment
	for _, field := range []struct {
		name   string
		target any
	}{{"id", &value.ID}, {"name", &value.Name}, {"path", &value.Path}, {"mime", &value.MIME}, {"size", &value.Size}} {
		if e := json.Unmarshal(fields[field.name], field.target); e != nil {
			return e
		}
	}
	*a = value
	return nil
}

// Return copies: source constant arrays cannot be modified by a consumer.
func TaskStates() []string     { return append([]string{}, taskStates...) }
func TerminalStates() []string { return append([]string{}, terminalStates...) }
