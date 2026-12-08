package workflows

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

type RunStatus string

const (
	RunPending  RunStatus = "pending"
	RunRunning  RunStatus = "running"
	RunSuccess  RunStatus = "success"
	RunError    RunStatus = "error"
	RunCanceled RunStatus = "canceled"
)

type NodeStatus string

const (
	NodePending NodeStatus = "pending"
	NodeRunning NodeStatus = "running"
	NodeSuccess NodeStatus = "success"
	NodeError   NodeStatus = "error"
	NodeSkipped NodeStatus = "skipped"
)

func (s *RunStatus) UnmarshalJSON(raw []byte) error {
	v, e := serdejson.ParseEnum(raw, []string{"pending", "running", "success", "error", "canceled"})
	if e != nil {
		return e
	}
	*s = RunStatus(v)
	return nil
}
func (s *NodeStatus) UnmarshalJSON(raw []byte) error {
	v, e := serdejson.ParseEnum(raw, []string{"pending", "running", "success", "error", "skipped"})
	if e != nil {
		return e
	}
	*s = NodeStatus(v)
	return nil
}

type Workflow struct {
	ID           string          `json:"id"`
	WorkspaceID  string          `json:"workspace_id"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Instructions string          `json:"instructions"`
	Graph        Graph           `json:"graph"`
	CreatedBy    string          `json:"created_by"`
	CreatedAt    chronotime.Time `json:"created_at"`
	UpdatedAt    chronotime.Time `json:"updated_at"`
	Version      int64           `json:"version"`
	OnRestart    string          `json:"on_restart"`
}
type SubagentActivity struct {
	ID          string           `json:"id"`
	Description string           `json:"description"`
	Status      string           `json:"status"`
	StartedAt   *chronotime.Time `json:"started_at,omitempty"`
	FinishedAt  *chronotime.Time `json:"finished_at,omitempty"`
}
type NodeActivity struct {
	Phase          string             `json:"phase"`
	UpdatedAt      chronotime.Time    `json:"updated_at"`
	LastProgressAt *chronotime.Time   `json:"last_progress_at,omitempty"`
	PendingTasks   uint32             `json:"pending_tasks"`
	Subagents      []SubagentActivity `json:"subagents"`
	HoldReason     *string            `json:"hold_reason,omitempty"`
}

// HumanEntry is the signed node history for answers, verification and steering.
type HumanEntry struct {
	Kind      string          `json:"kind"`
	Ask       *string         `json:"ask,omitempty"`
	Text      string          `json:"text"`
	Met       *bool           `json:"met,omitempty"`
	Revision  *string         `json:"revision,omitempty"`
	Iteration *uint32         `json:"iteration,omitempty"`
	By        string          `json:"by"`
	At        chronotime.Time `json:"at"`
}
type NodeRunState struct {
	NodeID     string           `json:"node_id"`
	Status     NodeStatus       `json:"status"`
	Output     json.RawMessage  `json:"output"`
	Error      *string          `json:"error"`
	Logs       []string         `json:"logs"`
	StartedAt  *chronotime.Time `json:"started_at,omitempty"`
	DurationMS *uint64          `json:"duration_ms"`
	Attempts   *uint32          `json:"attempts"`
	Sessions   []string         `json:"sessions"`
	ReviewIDs  []string         `json:"review_ids"`
	Activity   *NodeActivity    `json:"activity,omitempty"`
	// The shared Threads reference and optional retained digest from stored runs.
	Thread   json.RawMessage `json:"thread,omitempty"`
	HumanLog []HumanEntry    `json:"human_log,omitempty"`
}
type WorkflowCheckpoint struct {
	NodeID    string          `json:"node_id"`
	LoopID    string          `json:"loop_id"`
	Iteration uint64          `json:"iteration"`
	StepIndex uint64          `json:"step_index"`
	Kind      string          `json:"kind"`
	Name      string          `json:"name"`
	Status    NodeStatus      `json:"status"`
	Attempts  uint32          `json:"attempts"`
	Input     json.RawMessage `json:"input"`
	Output    json.RawMessage `json:"output"`
	Error     *string         `json:"error"`
	Logs      []string        `json:"logs"`
	UpdatedAt chronotime.Time `json:"updated_at"`
}
type WorkflowRun struct {
	ID              string               `json:"id"`
	WorkflowID      string               `json:"workflow_id"`
	WorkspaceID     string               `json:"workspace_id"`
	Status          RunStatus            `json:"status"`
	Input           json.RawMessage      `json:"input"`
	Nodes           []NodeRunState       `json:"nodes"`
	SteeringQueued  []string             `json:"steering_queued,omitempty"`
	Checkpoints     []WorkflowCheckpoint `json:"checkpoints,omitempty"`
	Error           *string              `json:"error"`
	StartedAt       chronotime.Time      `json:"started_at"`
	FinishedAt      *chronotime.Time     `json:"finished_at"`
	Rev             int64                `json:"rev"`
	WaitingApproval bool                 `json:"waiting_approval"`
	ApprovalNodeID  *string              `json:"approval_node_id"`
	ApprovedBy      *string              `json:"approved_by"`
	CreatedBy       *string              `json:"created_by"`
	ApprovalNote    *string              `json:"approval_note"`
	ApprovedAt      *chronotime.Time     `json:"approved_at"`
	WorkflowVersion *int64               `json:"workflow_version"`
	ProofPackID     *string              `json:"proof_pack_id"`
	ResumeAttempts  int64                `json:"resume_attempts"`
	ContextDir      *string              `json:"context_dir,omitempty"`
	Hold            *RunHold             `json:"hold,omitempty"`
	Overview        *runHistoryOverview  `json:"overview,omitempty"`
	holdSnapshot    *string

	// Used only by the currently owned manual-run driver; never stored or encoded.
	finishObservation func(string)
}
type ActiveWorkflowRun struct {
	RunID           string              `json:"run_id"`
	WorkflowID      string              `json:"workflow_id"`
	WorkspaceID     string              `json:"workspace_id"`
	WorkflowName    string              `json:"workflow_name"`
	Status          RunStatus           `json:"status"`
	StartedAt       chronotime.Time     `json:"started_at"`
	NodesTotal      uint32              `json:"nodes_total"`
	NodesDone       uint32              `json:"nodes_done"`
	WaitingApproval bool                `json:"waiting_approval"`
	Overview        *runHistoryOverview `json:"overview,omitempty"`
}
type WorkflowVersion struct {
	ID           string          `json:"id"`
	WorkflowID   string          `json:"workflow_id"`
	Version      int64           `json:"version"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Instructions string          `json:"instructions"`
	Graph        Graph           `json:"graph"`
	Note         string          `json:"note"`
	OnRestart    string          `json:"on_restart"`
	CreatedBy    string          `json:"created_by"`
	CreatedAt    chronotime.Time `json:"created_at"`
}
type WorkflowVersionSummary struct {
	ID         string          `json:"id"`
	WorkflowID string          `json:"workflow_id"`
	Version    int64           `json:"version"`
	Note       string          `json:"note"`
	CreatedBy  string          `json:"created_by"`
	CreatedAt  chronotime.Time `json:"created_at"`
}
type WorkflowTrigger struct {
	ID                  string           `json:"id"`
	WorkflowID          string           `json:"workflow_id"`
	Kind                string           `json:"kind"`
	Spec                json.RawMessage  `json:"spec"`
	Enabled             bool             `json:"enabled"`
	AdmissionGeneration int64            `json:"-"`
	CreatedAt           chronotime.Time  `json:"created_at"`
	ArmedAt             *chronotime.Time `json:"armed_at"`
}

func (a NodeActivity) MarshalJSON() ([]byte, error) {
	type plain NodeActivity
	v := plain(a)
	if v.Subagents == nil {
		v.Subagents = []SubagentActivity{}
	}
	return orderedjson.Marshal(v)
}
func (n NodeRunState) MarshalJSON() ([]byte, error) {
	type plain NodeRunState
	v := plain(n)
	if v.Logs == nil {
		v.Logs = []string{}
	}
	if v.Sessions == nil {
		v.Sessions = []string{}
	}
	if v.ReviewIDs == nil {
		v.ReviewIDs = []string{}
	}
	return orderedjson.Marshal(v)
}
func (c WorkflowCheckpoint) MarshalJSON() ([]byte, error) {
	type plain WorkflowCheckpoint
	v := plain(c)
	if v.Logs == nil {
		v.Logs = []string{}
	}
	return orderedjson.Marshal(v)
}
func (r WorkflowRun) MarshalJSON() ([]byte, error) {
	type plain WorkflowRun
	v := plain(r)
	if v.Nodes == nil {
		v.Nodes = []NodeRunState{}
	}
	return orderedjson.Marshal(v)
}
