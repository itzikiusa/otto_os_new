// Package swarmrepo owns the typed, shared Agent Swarm persistence domain.
// The first slice ports source authoritative reads used by Mission Control;
// it does not implement or simulate a Swarm coordinator/agent runtime.
package swarmrepo

import (
	"encoding/json"
	"otto/internal/chronotime"
)

type Swarm struct {
	ID             string           `json:"id"`
	WorkspaceID    string           `json:"workspace_id"`
	Name           string           `json:"name"`
	Description    string           `json:"description"`
	PresetSlug     *string          `json:"preset_slug"`
	Status         string           `json:"status"`
	Config         json.RawMessage  `json:"config"`
	MaxTotalRuns   *int64           `json:"max_total_runs"`
	MaxCostUSD     *float64         `json:"max_cost_usd"`
	MaxRuntimeSecs *int64           `json:"max_runtime_secs"`
	MaxAttempts    int64            `json:"max_attempts"`
	RunStartedAt   *chronotime.Time `json:"run_started_at"`
	PauseReason    *string          `json:"pause_reason"`
	CreatedBy      string           `json:"created_by"`
	CreatedAt      chronotime.Time  `json:"created_at"`
	UpdatedAt      chronotime.Time  `json:"updated_at"`
}
type SwarmProject struct {
	ID                string          `json:"id"`
	SwarmID           string          `json:"swarm_id"`
	WorkspaceID       string          `json:"workspace_id"`
	Name              string          `json:"name"`
	Description       string          `json:"description"`
	RepoPath          *string         `json:"repo_path"`
	GoalMD            *string         `json:"goal_md"`
	StoryID           *string         `json:"story_id"`
	Skills            json.RawMessage `json:"skills"`
	IntegrationBranch *string         `json:"integration_branch"`
	OriginChannel     *string         `json:"origin_channel"`
	OriginChat        *string         `json:"origin_chat"`
	OriginThread      *string         `json:"origin_thread"`
	Status            string          `json:"status"`
	OrderIdx          int64           `json:"order_idx"`
	CreatedBy         string          `json:"created_by"`
	CreatedAt         chronotime.Time `json:"created_at"`
	UpdatedAt         chronotime.Time `json:"updated_at"`
}
