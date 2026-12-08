package workflowhttp

import (
	"context"
	"errors"
)

// RepoRef is the minimal registered-repository identity workflow HTTP needs
// to validate workspace and repository path boundaries without importing
// internal/gitservice.
type RepoRef struct {
	ID   string
	Name string
	Path string
}

// RepoLocator narrows workflow HTTP's Git dependency to two read-only
// boundary operations. Default daemon wiring backs this with gitservice;
// neutral/plugin-only mode supplies NeutralRepoLocator so non-Git workflows
// and persisted workflow definitions stay functional while Git-scoped runs
// fail closed with a typed refusal.
type RepoLocator interface {
	ListAllRepos(ctx context.Context) ([]RepoRef, error)
	CommonDir(ctx context.Context, path string) (string, error)
}

// ErrGitCapabilityUnavailable is the sentinel returned when a caller starts a
// Git-scoped workflow run while the workflow host is running in neutral /
// plugin-only mode without an active Git runtime.
var ErrGitCapabilityUnavailable = errors.New("git capability unavailable in neutral workflow mode")

// NeutralGitRefusalError identifies a typed fail-closed refusal in neutral
// workflow mode. Persisted workflow definitions, triggers, and branch settings
// are never mutated or deleted when this refusal is returned.
type NeutralGitRefusalError struct {
	Operation string
}

func (e *NeutralGitRefusalError) Error() string {
	if e == nil || e.Operation == "" {
		return ErrGitCapabilityUnavailable.Error()
	}
	return ErrGitCapabilityUnavailable.Error() + ": " + e.Operation
}

func (e *NeutralGitRefusalError) Unwrap() error { return ErrGitCapabilityUnavailable }

type neutralGitMarker interface {
	isNeutralGit() bool
}

// NeutralRepoLocator implements RepoLocator for neutral/plugin-only builds
// without linking or invoking internal/gitservice.
type NeutralRepoLocator struct{}

// NewNeutralRepoLocator returns a fail-closed RepoLocator for neutral mode.
func NewNeutralRepoLocator() RepoLocator { return NeutralRepoLocator{} }

func (NeutralRepoLocator) isNeutralGit() bool { return true }

func (NeutralRepoLocator) ListAllRepos(context.Context) ([]RepoRef, error) { return nil, nil }

func (NeutralRepoLocator) CommonDir(context.Context, string) (string, error) {
	return "", &NeutralGitRefusalError{Operation: "worktree_common_dir"}
}

func isNeutralLocator(loc RepoLocator) bool {
	m, ok := loc.(neutralGitMarker)
	return ok && m.isNeutralGit()
}
