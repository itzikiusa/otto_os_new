package findingagents

import (
	"context"
	"errors"
	"otto/internal/core"
)

// RepoRef is the minimal read-only repository identity finding agents need
// to resolve a finding's repository path without importing gitservice in service.go.
type RepoRef struct {
	ID   string
	Path string
}

// RepoLookup narrows finding-agents repository queries to a single read-only call.
type RepoLookup interface {
	GetRepo(ctx context.Context, id string) (RepoRef, error)
}

// ErrGitCapabilityUnavailable is returned when Git is absent in neutral mode.
var ErrGitCapabilityUnavailable = errors.New("git capability unavailable in neutral finding-agents mode")

type neutralRepoLookup struct{}

// NewNeutralRepoLookup returns a fail-closed read-only RepoLookup that preserves
// finding/workspace state and permissions when built-in Git is absent.
func NewNeutralRepoLookup() RepoLookup { return neutralRepoLookup{} }

func (neutralRepoLookup) GetRepo(context.Context, string) (RepoRef, error) {
	return RepoRef{}, core.Error{Kind: core.Invalid, Detail: ErrGitCapabilityUnavailable.Error()}
}
