//go:build otto_git_plugin_only

package runwithotto

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/identity"
	"otto/internal/proof"
	"otto/internal/review"
	"otto/internal/state"
)

type RepoRef struct {
	ID           string  `json:"id"`
	WorkspaceID  string  `json:"workspace_id"`
	Name         string  `json:"name"`
	Path         string  `json:"path"`
	RemoteURL    *string `json:"remote_url"`
	Provider     *string `json:"provider"`
	GitAccountID *string `json:"git_account_id"`
}

type PRSummary struct {
	Number           uint64           `json:"number"`
	Title            string           `json:"title"`
	Author           string           `json:"author"`
	State            string           `json:"state"`
	SourceBranch     string           `json:"source_branch"`
	TargetBranch     string           `json:"target_branch"`
	UpdatedAt        chronotime.Time  `json:"updated_at"`
	CreatedAt        *chronotime.Time `json:"created_at,omitempty"`
	URL              string           `json:"url"`
	Draft            *bool            `json:"draft"`
	CIStatus         *string          `json:"ci_status"`
	Labels           []string         `json:"labels"`
	ReviewerWarnings []string         `json:"reviewer_warnings,omitempty"`
	HeadSHA          *string          `json:"head_sha,omitempty"`
	IsMine           bool             `json:"is_mine,omitempty"`
	AsksMe           bool             `json:"asks_me,omitempty"`
}

type CreatePRRequest struct {
	Title         string    `json:"title"`
	Description   string    `json:"description"`
	SourceBranch  string    `json:"source_branch"`
	TargetBranch  string    `json:"target_branch"`
	ProofPackID   *string   `json:"proof_pack_id"`
	AllowUnproven *bool     `json:"allow_unproven"`
	Draft         *bool     `json:"draft"`
	Reviewers     *[]string `json:"reviewers"`
}

type FileChange struct {
	Path     string  `json:"path"`
	OrigPath *string `json:"orig_path"`
	Kind     string  `json:"kind"`
	Staged   bool    `json:"staged"`
	Unstaged bool    `json:"unstaged"`
}

// Options binds actual host-owned dependencies. It grants no caller authority;
// source HTTP/workspace authorizers remain a separate mandatory binding.
type Options struct {
	Store     *state.Store
	Proof     *proof.Service
	Secrets   SecretReader
	DataDir   string
	GitHost   RunGitHost
	Lifecycle context.Context
}

type serviceGitFields struct{}

func (*Options) cloneGitOptions() {}

func (s *Service) initGitHost() {
	if !nilRunGitHost(s.o.GitHost) {
		s.gitHost = s.o.GitHost
		return
	}
	s.gitHost = NewNeutralRunGitHost()
}

func (r *Runtime) draftPRForRun(context.Context, identity.User, Run, string) (review.DraftPRResponse, error) {
	return review.DraftPRResponse{}, gitDisabledError()
}
