// Package automation ports scheduled-task and goal-loop domain/persistence.
// Repositories borrow the selected daemon Store; they never activate a task.
package automation

import "encoding/json"

type ScheduledTask struct {
	ID                  string          `json:"id"`
	WorkspaceID         string          `json:"workspace_id"`
	Name                string          `json:"name"`
	Kind                string          `json:"kind"`
	Prompt              string          `json:"prompt"`
	Skill               *string         `json:"skill"`
	Provider            string          `json:"provider"`
	Model               string          `json:"model"`
	CWD                 string          `json:"cwd"`
	Schedule            json.RawMessage `json:"schedule"`
	Destination         json.RawMessage `json:"destination"`
	Enabled             bool            `json:"enabled"`
	Timezone            string          `json:"timezone"`
	WorkflowID          *string         `json:"workflow_id"`
	Sandbox             string          `json:"sandbox"`
	MaxRetries          int64           `json:"max_retries"`
	NotifyOnChange      bool            `json:"notify_on_change"`
	AttachProof         bool            `json:"attach_proof"`
	ScheduleGeneration  int64           `json:"-"`
	AdmissionGeneration int64           `json:"-"`
	LastRunAt           *string         `json:"last_run_at"`
	LastStatus          *string         `json:"last_status"`
	NextRunAt           *string         `json:"next_run_at"`
	ArmedAt             *string         `json:"armed_at"`
	CreatedBy           *string         `json:"created_by"`
	CreatedAt           string          `json:"created_at"`
	UpdatedAt           string          `json:"updated_at"`
}
type ScheduledTaskRun struct {
	ID              string  `json:"id"`
	TaskID          string  `json:"task_id"`
	WorkspaceID     string  `json:"workspace_id"`
	Status          string  `json:"status"`
	Trigger         string  `json:"trigger"`
	StartedAt       string  `json:"started_at"`
	FinishedAt      *string `json:"finished_at"`
	Summary         string  `json:"summary"`
	ReportPath      *string `json:"report_path"`
	ReportRel       *string `json:"report_rel"`
	Delivered       bool    `json:"delivered"`
	DeliveryError   *string `json:"delivery_error"`
	Error           *string `json:"error"`
	SessionID       *string `json:"session_id"`
	ReportHash      *string `json:"report_hash"`
	ProofPackID     *string `json:"proof_pack_id"`
	Attempts        int64   `json:"attempts"`
	SkippedDelivery bool    `json:"skipped_delivery"`
	WorkflowRunID   *string `json:"workflow_run_id"`
	CreatedAt       string  `json:"created_at"`
}
type NewScheduledTask struct {
	WorkspaceID, Name, Kind, Prompt string
	Skill                           *string
	Provider, Model, CWD            string
	Schedule, Destination           json.RawMessage
	Enabled                         bool
	CreatedBy                       *string
	Timezone                        string
	WorkflowID                      *string
	Sandbox                         string
	MaxRetries                      int64
	NotifyOnChange, AttachProof     bool
}

func DefaultScheduledTask(workspace, name string) NewScheduledTask {
	return NewScheduledTask{WorkspaceID: workspace, Name: name, Kind: "agent_prompt", Provider: "claude", Schedule: json.RawMessage("null"), Destination: json.RawMessage("null"), Enabled: true, Timezone: "UTC", Sandbox: "none"}
}

// **string distinguishes unchanged (nil) from explicitly cleared (&nil).
type ScheduledTaskPatch struct {
	Name, Prompt                *string
	Skill                       **string
	Provider, Model, CWD        *string
	Schedule, Destination       *json.RawMessage
	Enabled                     *bool
	Timezone                    *string
	WorkflowID                  **string
	Sandbox                     *string
	MaxRetries                  *int64
	NotifyOnChange, AttachProof *bool
}
type NewRun struct{ TaskID, WorkspaceID, Trigger string }
type FinishRun struct {
	Status, Summary                                          string
	ReportPath, ReportRel                                    *string
	Delivered                                                bool
	DeliveryError, Error, SessionID, ReportHash, ProofPackID *string
	Attempts                                                 int64
	SkippedDelivery                                          bool
	WorkflowRunID                                            *string
}
