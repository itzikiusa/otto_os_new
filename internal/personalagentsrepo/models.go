// Package personalagentsrepo owns the source Personal Agents and agent-room
// persistence/domain. It borrows the selected state Store and starts no engine.
package personalagentsrepo

import "encoding/json"

type PersonalAgent struct {
	AdmissionGeneration int64           `json:"-"`
	ID                  string          `json:"id"`
	WorkspaceID         string          `json:"workspace_id"`
	Name                string          `json:"name"`
	Avatar              string          `json:"avatar"`
	SoulMD              string          `json:"soul_md"`
	Provider            string          `json:"provider"`
	Model               string          `json:"model"`
	CWD                 string          `json:"cwd"`
	Browser             bool            `json:"browser"`
	Delivery            json.RawMessage `json:"delivery"`
	Enabled             bool            `json:"enabled"`
	ChatSessionID       *string         `json:"chat_session_id"`
	CreatedBy           *string         `json:"created_by"`
	CreatedAt           string          `json:"created_at"`
	UpdatedAt           string          `json:"updated_at"`
}
type PersonalAgentSchedule struct {
	ScheduleGeneration  int64           `json:"-"`
	AdmissionGeneration int64           `json:"-"`
	ID                  string          `json:"id"`
	AgentID             string          `json:"agent_id"`
	Schedule            json.RawMessage `json:"schedule"`
	Timezone            string          `json:"timezone"`
	Directive           string          `json:"directive"`
	Enabled             bool            `json:"enabled"`
	LastRunAt           *string         `json:"last_run_at"`
	NextRunAt           *string         `json:"next_run_at"`
	ArmedAt             *string         `json:"armed_at"`
	Permission          string          `json:"permission"`
	CreatedAt           string          `json:"created_at"`
	UpdatedAt           string          `json:"updated_at"`
}
type PersonalAgentRun struct {
	ID              string               `json:"id"`
	AgentID         string               `json:"agent_id"`
	ScheduleID      *string              `json:"schedule_id"`
	WorkspaceID     string               `json:"workspace_id"`
	Status          string               `json:"status"`
	Trigger         string               `json:"trigger"`
	StartedAt       string               `json:"started_at"`
	FinishedAt      *string              `json:"finished_at"`
	Summary         string               `json:"summary"`
	ReportPath      *string              `json:"report_path"`
	ReportRel       *string              `json:"report_rel"`
	Delivered       bool                 `json:"delivered"`
	DeliveryError   *string              `json:"delivery_error"`
	Error           *string              `json:"error"`
	SessionID       *string              `json:"session_id"`
	ReportHash      *string              `json:"report_hash"`
	Attempts        int64                `json:"attempts"`
	SkippedDelivery bool                 `json:"skipped_delivery"`
	Mode            string               `json:"mode"`
	GoalID          *string              `json:"goal_id"`
	ReadOnly        bool                 `json:"read_only"`
	CreatedAt       string               `json:"created_at"`
	ProactiveStamp  *ProactiveStampClaim `json:"-"`
}
type ProactiveStampClaim struct {
	Previous *string
	Admitted string
}
type AgentPersonality struct {
	Preset string `json:"preset"`
	Note   string `json:"note"`
}
type AgentAutonomy struct {
	Proactive   ProactiveConfig   `json:"proactive"`
	Goals       []StandingGoal    `json:"goals"`
	Rules       []AgentRule       `json:"rules"`
	Primary     bool              `json:"primary"`
	Personality *AgentPersonality `json:"personality,omitempty"`
}
type ProactiveConfig struct {
	Enabled    bool   `json:"enabled"`
	RunsPerDay uint32 `json:"runs_per_day"`
	MaxMinutes uint32 `json:"max_minutes"`
}
type StandingGoal struct {
	ID        string  `json:"id"`
	Text      string  `json:"text"`
	Enabled   bool    `json:"enabled"`
	LastRunAt *string `json:"last_run_at"`
}
type AgentRule struct {
	ID      string           `json:"id"`
	Text    string           `json:"text"`
	Enforce *RuleEnforcement `json:"enforce"`
}
type RuleEnforcement struct {
	Kind  string   `json:"kind"`
	Terms []string `json:"terms"`
}
type AgentRoom struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id"`
	Name        string  `json:"name"`
	CreatedBy   *string `json:"created_by"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}
type AgentRoomMessage struct {
	ID         string `json:"id"`
	RoomID     string `json:"room_id"`
	AuthorKind string `json:"author_kind"`
	AuthorID   string `json:"author_id"`
	Text       string `json:"text"`
	CreatedAt  string `json:"created_at"`
}
type RoomActivity struct {
	MessageCount  int64   `json:"message_count"`
	LastMessageAt *string `json:"last_message_at"`
}

type NewPersonalAgent struct {
	WorkspaceID, Name, Avatar, SoulMD, Provider, Model, CWD string
	Browser                                                 bool
	Delivery                                                json.RawMessage
	Enabled                                                 bool
	CreatedBy                                               *string
}

func NewPersonalAgentDefaults(workspaceID, name string) NewPersonalAgent {
	return NewPersonalAgent{WorkspaceID: workspaceID, Name: name, Provider: "claude", Delivery: json.RawMessage(`{"type":"none"}`), Enabled: true}
}

type PersonalAgentPatch struct {
	Name, Avatar, SoulMD, Provider, Model, CWD *string
	Browser                                    *bool
	Delivery                                   *json.RawMessage
	Enabled                                    *bool
}
type NewAgentSchedule struct {
	AgentID             string
	Schedule            json.RawMessage
	Timezone, Directive string
	Enabled             bool
}
type AgentSchedulePatch struct {
	Schedule            *json.RawMessage
	Timezone, Directive *string
	Enabled             *bool
	RearmAt             *string
	ResetOnce           bool
}
type NewAgentRun struct {
	AgentID              string
	ScheduleID           *string
	WorkspaceID, Trigger string
}
type FinishAgentRun struct {
	Status, Summary                             string
	ReportPath, ReportRel                       *string
	Delivered                                   bool
	DeliveryError, Error, SessionID, ReportHash *string
	Attempts                                    int64
	SkippedDelivery                             bool
}
type NewRoomMessage struct{ RoomID, AuthorKind, AuthorID, Text string }
type EnabledSchedule struct {
	Schedule PersonalAgentSchedule
	Agent    PersonalAgent
}
type ProactiveAgent struct {
	Agent    PersonalAgent
	Autonomy AgentAutonomy
}
