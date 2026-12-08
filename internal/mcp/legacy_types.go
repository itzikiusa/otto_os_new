package mcp

import "otto/internal/chronotime"

// LegacyServer is the user-managed launcher-facing source DTO. Unlike the
// augmented registry DTO, its timestamps are parsed UTC values and it exposes
// the opaque secret reference (never the secret blob).
type LegacyServer struct {
	ID            string            `json:"id"`
	WorkspaceID   string            `json:"workspace_id"`
	Name          string            `json:"name"`
	Command       string            `json:"command"`
	Args          []string          `json:"args"`
	Env           map[string]string `json:"env"`
	SecretEnvKeys []string          `json:"secret_env_keys"`
	SecretRef     *string           `json:"secret_ref"`
	Enabled       bool              `json:"enabled"`
	CreatedBy     string            `json:"created_by"`
	CreatedAt     chronotime.Time   `json:"created_at"`
	UpdatedAt     chronotime.Time   `json:"updated_at"`
}
type NewLegacyServer struct {
	WorkspaceID, Name, Command, CreatedBy string
	Args                                  []string
	Env                                   map[string]string
	Enabled                               bool
}
