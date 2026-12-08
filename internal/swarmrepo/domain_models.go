package swarmrepo

import (
	"encoding/json"
	"otto/internal/chronotime"
)

type SwarmAgent struct {
	ID             string           `json:"id"`
	SwarmID        string           `json:"swarm_id"`
	WorkspaceID    string           `json:"workspace_id"`
	Name           string           `json:"name"`
	Title          string           `json:"title"`
	ReportsTo      *string          `json:"reports_to"`
	Provider       string           `json:"provider"`
	Model          *string          `json:"model"`
	SoulName       *string          `json:"soul_name"`
	SoulMD         *string          `json:"soul_md"`
	Specialization string           `json:"specialization"`
	ScopeMD        string           `json:"scope_md"`
	Skills         json.RawMessage  `json:"skills"`
	Schedule       *json.RawMessage `json:"schedule"`
	CWDMode        *string          `json:"cwd_mode"`
	Avatar         string           `json:"avatar"`
	Status         string           `json:"status"`
	OrderIdx       int64            `json:"order_idx"`
	CreatedBy      string           `json:"created_by"`
	CreatedAt      chronotime.Time  `json:"created_at"`
	UpdatedAt      chronotime.Time  `json:"updated_at"`
}

type SwarmTask struct {
	ID              string          `json:"id"`
	ProjectID       string          `json:"project_id"`
	SwarmID         string          `json:"swarm_id"`
	WorkspaceID     string          `json:"workspace_id"`
	Title           string          `json:"title"`
	Description     string          `json:"description"`
	AssigneeAgentID *string         `json:"assignee_agent_id"`
	Status          string          `json:"status"`
	Priority        string          `json:"priority"`
	ParentTaskID    *string         `json:"parent_task_id"`
	DependsOn       json.RawMessage `json:"depends_on"`
	Labels          json.RawMessage `json:"labels"`
	ResultRef       *string         `json:"result_ref"`
	Delegated       bool            `json:"delegated"`
	Attempts        int64           `json:"attempts"`
	OrderIdx        int64           `json:"order_idx"`
	CreatedBy       string          `json:"created_by"`
	CreatedAt       chronotime.Time `json:"created_at"`
	UpdatedAt       chronotime.Time `json:"updated_at"`
}

type SwarmRun struct {
	ID           string           `json:"id"`
	SwarmID      string           `json:"swarm_id"`
	WorkspaceID  string           `json:"workspace_id"`
	ProjectID    *string          `json:"project_id"`
	TaskID       *string          `json:"task_id"`
	AgentID      string           `json:"agent_id"`
	SessionID    *string          `json:"session_id"`
	Kind         string           `json:"kind"`
	Trigger      string           `json:"trigger"`
	Status       string           `json:"status"`
	Attempt      int64            `json:"attempt"`
	Summary      *string          `json:"summary"`
	Result       *json.RawMessage `json:"result"`
	Error        *string          `json:"error"`
	TokensInput  *int64           `json:"tokens_input"`
	TokensOutput *int64           `json:"tokens_output"`
	CostUSD      *float64         `json:"cost_usd"`
	EnqueuedAt   chronotime.Time  `json:"enqueued_at"`
	StartedAt    *chronotime.Time `json:"started_at"`
	FinishedAt   *chronotime.Time `json:"finished_at"`
}

type SwarmMessage struct {
	ID            string          `json:"id"`
	SwarmID       string          `json:"swarm_id"`
	WorkspaceID   string          `json:"workspace_id"`
	ProjectID     *string         `json:"project_id"`
	TaskID        *string         `json:"task_id"`
	RunID         *string         `json:"run_id"`
	AuthorAgentID *string         `json:"author_agent_id"`
	AuthorUserID  *string         `json:"author_user_id"`
	ToAgentID     *string         `json:"to_agent_id"`
	Kind          string          `json:"kind"`
	Body          string          `json:"body"`
	Meta          json.RawMessage `json:"meta"`
	CreatedAt     chronotime.Time `json:"created_at"`
}

type SwarmGoal struct {
	ID          string           `json:"id"`
	SwarmID     string           `json:"swarm_id"`
	WorkspaceID string           `json:"workspace_id"`
	ProjectID   *string          `json:"project_id"`
	TaskID      *string          `json:"task_id"`
	Kind        string           `json:"kind"`
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Metric      *string          `json:"metric"`
	Comparator  *string          `json:"comparator"`
	TargetValue *float64         `json:"target_value"`
	BlockValue  *float64         `json:"block_value"`
	VerifyCmd   *string          `json:"verify_cmd"`
	MaxRetries  int64            `json:"max_retries"`
	Blocking    bool             `json:"blocking"`
	Status      string           `json:"status"`
	Verdict     *json.RawMessage `json:"verdict"`
	Iterations  int64            `json:"iterations"`
	OrderIdx    int64            `json:"order_idx"`
	CreatedBy   string           `json:"created_by"`
	CreatedAt   chronotime.Time  `json:"created_at"`
	UpdatedAt   chronotime.Time  `json:"updated_at"`
}

type SwarmChannelTrigger struct {
	ID          string          `json:"id"`
	SwarmID     string          `json:"swarm_id"`
	WorkspaceID string          `json:"workspace_id"`
	Channel     string          `json:"channel"`
	MatchChat   string          `json:"match_chat"`
	Keyword     string          `json:"keyword"`
	RepoPath    *string         `json:"repo_path"`
	AutoStart   bool            `json:"auto_start"`
	Reply       bool            `json:"reply"`
	Enabled     bool            `json:"enabled"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   chronotime.Time `json:"created_at"`
	UpdatedAt   chronotime.Time `json:"updated_at"`
}

type NewSwarm struct {
	WorkspaceID    string          `json:"workspace_id"`
	Name           string          `json:"name"`
	Description    string          `json:"description"`
	PresetSlug     *string         `json:"preset_slug"`
	Config         json.RawMessage `json:"config"`
	MaxTotalRuns   *int64          `json:"max_total_runs"`
	MaxCostUSD     *float64        `json:"max_cost_usd"`
	MaxRuntimeSecs *int64          `json:"max_runtime_secs"`
	MaxAttempts    *int64          `json:"max_attempts"`
	CreatedBy      string          `json:"created_by"`
}

type SwarmPatch struct {
	Name            *string          `json:"name"`
	Description     *string          `json:"description"`
	Status          *string          `json:"status"`
	Config          *json.RawMessage `json:"config"`
	MaxTotalRuns    **int64          `json:"max_total_runs"`
	MaxCostUSD      **float64        `json:"max_cost_usd"`
	MaxRuntimeSecs  **int64          `json:"max_runtime_secs"`
	MaxAttempts     *int64           `json:"max_attempts"`
	PromptUpdatedBy *string          `json:"prompt_updated_by"`
}

type SwarmSpend struct {
	TotalRuns int64   `json:"total_runs"`
	CostUSD   float64 `json:"cost_usd"`
}

type NewAgent struct {
	SwarmID        string           `json:"swarm_id"`
	WorkspaceID    string           `json:"workspace_id"`
	Name           string           `json:"name"`
	Title          string           `json:"title"`
	ReportsTo      *string          `json:"reports_to"`
	Provider       string           `json:"provider"`
	Model          *string          `json:"model"`
	SoulName       *string          `json:"soul_name"`
	SoulMD         *string          `json:"soul_md"`
	Specialization string           `json:"specialization"`
	ScopeMD        string           `json:"scope_md"`
	Skills         json.RawMessage  `json:"skills"`
	Schedule       *json.RawMessage `json:"schedule"`
	CWDMode        *string          `json:"cwd_mode"`
	Avatar         string           `json:"avatar"`
	OrderIdx       int64            `json:"order_idx"`
	CreatedBy      string           `json:"created_by"`
}

type AgentPatch struct {
	Name           *string           `json:"name"`
	Title          *string           `json:"title"`
	ReportsTo      **string          `json:"reports_to"`
	Provider       *string           `json:"provider"`
	Model          **string          `json:"model"`
	SoulName       **string          `json:"soul_name"`
	SoulMD         **string          `json:"soul_md"`
	Specialization *string           `json:"specialization"`
	ScopeMD        *string           `json:"scope_md"`
	Skills         *json.RawMessage  `json:"skills"`
	Schedule       **json.RawMessage `json:"schedule"`
	CWDMode        **string          `json:"cwd_mode"`
	Avatar         *string           `json:"avatar"`
	Status         *string           `json:"status"`
	OrderIdx       *int64            `json:"order_idx"`
}

type NewProject struct {
	SwarmID     string  `json:"swarm_id"`
	WorkspaceID string  `json:"workspace_id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	RepoPath    *string `json:"repo_path"`
	GoalMD      *string `json:"goal_md"`
	StoryID     *string `json:"story_id"`
	OrderIdx    int64   `json:"order_idx"`
	CreatedBy   string  `json:"created_by"`
}

type ProjectPatch struct {
	Name              *string          `json:"name"`
	Description       *string          `json:"description"`
	RepoPath          **string         `json:"repo_path"`
	GoalMD            **string         `json:"goal_md"`
	StoryID           **string         `json:"story_id"`
	Skills            *json.RawMessage `json:"skills"`
	IntegrationBranch **string         `json:"integration_branch"`
	OriginChannel     **string         `json:"origin_channel"`
	OriginChat        **string         `json:"origin_chat"`
	OriginThread      **string         `json:"origin_thread"`
	Status            *string          `json:"status"`
	OrderIdx          *int64           `json:"order_idx"`
	PromptUpdatedBy   *string          `json:"prompt_updated_by"`
}

type NewGoal struct {
	SwarmID     string   `json:"swarm_id"`
	WorkspaceID string   `json:"workspace_id"`
	ProjectID   *string  `json:"project_id"`
	TaskID      *string  `json:"task_id"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Metric      *string  `json:"metric"`
	Comparator  *string  `json:"comparator"`
	TargetValue *float64 `json:"target_value"`
	BlockValue  *float64 `json:"block_value"`
	VerifyCmd   *string  `json:"verify_cmd"`
	MaxRetries  int64    `json:"max_retries"`
	Blocking    bool     `json:"blocking"`
	OrderIdx    int64    `json:"order_idx"`
	CreatedBy   string   `json:"created_by"`
}

type GoalPatch struct {
	Title       *string           `json:"title"`
	Description *string           `json:"description"`
	Metric      **string          `json:"metric"`
	Comparator  **string          `json:"comparator"`
	TargetValue **float64         `json:"target_value"`
	BlockValue  **float64         `json:"block_value"`
	VerifyCmd   **string          `json:"verify_cmd"`
	MaxRetries  *int64            `json:"max_retries"`
	Blocking    *bool             `json:"blocking"`
	Status      *string           `json:"status"`
	Verdict     **json.RawMessage `json:"verdict"`
	Iterations  *int64            `json:"iterations"`
	OrderIdx    *int64            `json:"order_idx"`
	UpdatedBy   *string           `json:"updated_by"`
}

type NewTrigger struct {
	SwarmID     string  `json:"swarm_id"`
	WorkspaceID string  `json:"workspace_id"`
	Channel     string  `json:"channel"`
	MatchChat   string  `json:"match_chat"`
	Keyword     string  `json:"keyword"`
	RepoPath    *string `json:"repo_path"`
	AutoStart   bool    `json:"auto_start"`
	Reply       bool    `json:"reply"`
	Enabled     bool    `json:"enabled"`
	CreatedBy   string  `json:"created_by"`
}

type TriggerPatch struct {
	Channel   *string  `json:"channel"`
	MatchChat *string  `json:"match_chat"`
	Keyword   *string  `json:"keyword"`
	RepoPath  **string `json:"repo_path"`
	AutoStart *bool    `json:"auto_start"`
	Reply     *bool    `json:"reply"`
	Enabled   *bool    `json:"enabled"`
}

type NewTask struct {
	ProjectID       string          `json:"project_id"`
	SwarmID         string          `json:"swarm_id"`
	WorkspaceID     string          `json:"workspace_id"`
	Title           string          `json:"title"`
	Description     string          `json:"description"`
	AssigneeAgentID *string         `json:"assignee_agent_id"`
	Status          string          `json:"status"`
	Priority        string          `json:"priority"`
	ParentTaskID    *string         `json:"parent_task_id"`
	DependsOn       json.RawMessage `json:"depends_on"`
	Labels          json.RawMessage `json:"labels"`
	OrderIdx        int64           `json:"order_idx"`
	CreatedBy       string          `json:"created_by"`
}

type TaskPatch struct {
	Title           *string          `json:"title"`
	Description     *string          `json:"description"`
	AssigneeAgentID **string         `json:"assignee_agent_id"`
	Status          *string          `json:"status"`
	Priority        *string          `json:"priority"`
	DependsOn       *json.RawMessage `json:"depends_on"`
	Labels          *json.RawMessage `json:"labels"`
	ResultRef       **string         `json:"result_ref"`
	Delegated       *bool            `json:"delegated"`
	OrderIdx        *int64           `json:"order_idx"`
	PromptUpdatedBy *string          `json:"prompt_updated_by"`
}

type NewRun struct {
	SwarmID     string  `json:"swarm_id"`
	WorkspaceID string  `json:"workspace_id"`
	ProjectID   *string `json:"project_id"`
	TaskID      *string `json:"task_id"`
	AgentID     string  `json:"agent_id"`
	Kind        string  `json:"kind"`
	Trigger     string  `json:"trigger"`
}

type RunPatch struct {
	SessionID    **string          `json:"session_id"`
	Status       *string           `json:"status"`
	Attempt      *int64            `json:"attempt"`
	Summary      **string          `json:"summary"`
	Result       **json.RawMessage `json:"result"`
	Error        **string          `json:"error"`
	TokensInput  **int64           `json:"tokens_input"`
	TokensOutput **int64           `json:"tokens_output"`
	CostUSD      **float64         `json:"cost_usd"`
	StartedAt    **chronotime.Time `json:"started_at"`
	FinishedAt   **chronotime.Time `json:"finished_at"`
}

type NewMessage struct {
	SwarmID       string          `json:"swarm_id"`
	WorkspaceID   string          `json:"workspace_id"`
	ProjectID     *string         `json:"project_id"`
	TaskID        *string         `json:"task_id"`
	RunID         *string         `json:"run_id"`
	AuthorAgentID *string         `json:"author_agent_id"`
	AuthorUserID  *string         `json:"author_user_id"`
	ToAgentID     *string         `json:"to_agent_id"`
	Kind          string          `json:"kind"`
	Body          string          `json:"body"`
	Meta          json.RawMessage `json:"meta"`
}

type RunFilter struct {
	WorkspaceID *string `json:"workspace_id"`
	SwarmID     *string `json:"swarm_id"`
	ProjectID   *string `json:"project_id"`
	AgentID     *string `json:"agent_id"`
	Status      *string `json:"status"`
}

type PromptScope uint8

const (
	PromptTask PromptScope = iota
	PromptProject
	PromptSwarm
)

type PromptEdit struct {
	UserID string
	At     chronotime.Time
}
