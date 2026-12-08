package swarmhttp

import (
	"context"
	"errors"
	"otto/internal/state"
)

// RepoSummary is the minimal read-only workspace repository identity Swarm HTTP
// webhooks need to validate an optional repo_path without importing gitservice.
type RepoSummary struct {
	ID   string
	Name string
	Path string
}

// RepoReader narrows Swarm HTTP's Git dependency to read-only workspace listing.
type RepoReader interface {
	UsesStore(store *state.Store) bool
	ListWorkspaceRepos(ctx context.Context, workspaceID string) ([]RepoSummary, error)
}

// ErrGitCapabilityUnavailable is returned when a Swarm webhook specifies repo_path
// while running in neutral/no-Git mode.
var ErrGitCapabilityUnavailable = errors.New("git capability unavailable in neutral swarm mode")

type neutralRepoReader struct {
	store *state.Store
}

// NewNeutralRepoReader returns a store-bound read-only RepoReader for neutral
// mode. Workspace state and permissions remain intact; webhook repo_path fails closed.
func NewNeutralRepoReader(store *state.Store) RepoReader {
	return &neutralRepoReader{store: store}
}

func (n *neutralRepoReader) UsesStore(store *state.Store) bool {
	return n != nil && n.store != nil && n.store == store
}

func (n *neutralRepoReader) ListWorkspaceRepos(context.Context, string) ([]RepoSummary, error) {
	return nil, ErrGitCapabilityUnavailable
}
