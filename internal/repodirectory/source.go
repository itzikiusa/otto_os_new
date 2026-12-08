package repodirectory

import (
	"context"
	"errors"
)

// Repo is the minimal repository identity needed by repodirectory matching and
// listing without coupling internal/repodirectory to otto/internal/gitservice.
type Repo struct {
	ID           string
	WorkspaceID  string
	Name         string
	Path         string
	RemoteURL    *string
	Provider     *string
	GitAccountID *string
	Forge        *string
}

// RepoSource provides registered repository listing and optional read-only
// local checkout fallback probing (toplevel + origin remote URL).
type RepoSource interface {
	ListAllRepos(ctx context.Context) ([]Repo, error)
	CheckoutToplevel(ctx context.Context, path string) (string, error)
	CheckoutOriginURL(ctx context.Context, toplevel string) (string, error)
}

var errGitRuntimeUnavailable = errors.New("git runtime is not installed")

// NeutralRepoSource returns an empty repository list and declines checkout
// probing when no Git runtime is installed, preserving authorization and
// workspace-scope enforcement without spawning Git processes.
type NeutralRepoSource struct{}

func (NeutralRepoSource) ListAllRepos(context.Context) ([]Repo, error) {
	return nil, nil
}

func (NeutralRepoSource) CheckoutToplevel(context.Context, string) (string, error) {
	return "", errGitRuntimeUnavailable
}

func (NeutralRepoSource) CheckoutOriginURL(context.Context, string) (string, error) {
	return "", errGitRuntimeUnavailable
}

// NewNeutralRepoSource returns the default-safe neutral RepoSource.
func NewNeutralRepoSource() RepoSource {
	return NeutralRepoSource{}
}
