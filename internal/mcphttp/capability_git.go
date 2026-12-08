package mcphttp

import (
	"context"

	"otto/internal/core"
)

// CapabilityRepo is the minimal repository identity required by MCP workspace
// proof-pack assembly without coupling mcphttp to otto/internal/gitservice.
type CapabilityRepo struct {
	ID          string
	WorkspaceID string
	Name        string
	Path        string
}

// CapabilityGitHost bridges an installed Git runtime into MCP workspace
// proof-pack assembly.
type CapabilityGitHost interface {
	GetRepo(ctx context.Context, id string) (CapabilityRepo, error)
	ReadCapabilityGit(ctx context.Context, path string, args []string) (string, error)
}

// NeutralCapabilityGitHost refuses repository-scoped MCP proof-pack reads with
// a typed Conflict when no Git runtime is installed, while leaving non-repo
// proof-packs (goal_loop), code-search, context-packet, and MCP server settings intact.
type NeutralCapabilityGitHost struct{}

func (NeutralCapabilityGitHost) GetRepo(context.Context, string) (CapabilityRepo, error) {
	return CapabilityRepo{}, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}

func (NeutralCapabilityGitHost) ReadCapabilityGit(context.Context, string, []string) (string, error) {
	return "", core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}

// NewNeutralCapabilityGitHost returns the default-safe neutral Git capability host.
func NewNeutralCapabilityGitHost() CapabilityGitHost {
	return NeutralCapabilityGitHost{}
}
