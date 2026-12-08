//go:build otto_git_plugin_only

package review

import (
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/findingsrepo"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/issues"
	"otto/internal/meta"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/settings"
	"otto/internal/workspaces"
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

type ResolvedBase struct{ DiffRef, Branch string }

type DiffLine struct {
	Origin  string  `json:"origin"`
	Content string  `json:"content"`
	OldLine *uint32 `json:"old_line"`
	NewLine *uint32 `json:"new_line"`
}

type DiffHunk struct {
	Header string     `json:"header"`
	Lines  []DiffLine `json:"lines"`
}

type FileDiff struct {
	Fingerprint  string     `json:"fingerprint"`
	Path         string     `json:"path"`
	OldPath      *string    `json:"old_path"`
	IsBinary     bool       `json:"is_binary"`
	Hunks        []DiffHunk `json:"hunks"`
	TooLarge     *bool      `json:"too_large"`
	HunksOmitted *bool      `json:"hunks_omitted,omitempty"`
	Added        *uint32    `json:"added"`
	Deleted      *uint32    `json:"deleted"`
	Status       *string    `json:"status,omitempty"`
	Language     *string    `json:"language"`
}

type DiffResponse struct {
	Files             []FileDiff `json:"files"`
	Truncated         *bool      `json:"truncated,omitempty"`
	TotalAdded        *uint64    `json:"total_added,omitempty"`
	TotalDeleted      *uint64    `json:"total_deleted,omitempty"`
	RenamesIncomplete *bool      `json:"renames_incomplete,omitempty"`
}

type RuntimeOptions struct {
	Reviews       *Repository
	Users         *identity.Repo
	Workspaces    *workspaces.Repo
	GitHost       ReviewGitHost
	Manager       *sessionmanager.Manager
	Runs          *agentrun.Service
	Registry      *meta.Registry
	Resolver      *providerresolve.Resolver
	Library       *contextengine.Library
	Trust         *sessionmanager.TrustStore
	Settings      *settings.SettingsRepo
	Events        *events.Bus
	Findings      *findingsrepo.Repository
	FindingEvents *findingsrepo.Events
	Proof         *proof.Service
	Feedback      *improve.FeedbackService
	Home, TempDir string
	Pool          *ReviewerPool
}

// PRServices borrows the daemon's credential authority and shared issue pool.
// Runtime.Close must join reviews before these dependencies are closed.
type PRServices struct {
	Secrets SecretReader
	Issues  *issues.Repository
	Clients *issues.ClientPool
}

func (o RuntimeOptions) hasGitHost() bool {
	return !nilReviewGitHost(o.GitHost)
}

func (o *RuntimeOptions) resolveGitHost() ReviewGitHost {
	if !nilReviewGitHost(o.GitHost) {
		return o.GitHost
	}
	return nil
}
