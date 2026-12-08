package automation

import (
	"context"
	"otto/internal/core"
)

// AutomationRawOutput is the narrow bounded raw command output needed by CaptureGoalWork.
type AutomationRawOutput struct {
	Stdout   []byte
	ExitCode int
	Cut      bool
}

// AutomationDiffStats is the narrow diff summary projection needed by GoalService.assembleProof.
type AutomationDiffStats struct {
	FilesChanged int
	Added        uint32
	Deleted      uint32
}

// AutomationGitWorktree narrows local Git operations used by goal loops and scheduled task worktrees.
type AutomationGitWorktree interface {
	Close()
	ReadRawCapped(ctx context.Context, args []string, maximum int) (AutomationRawOutput, error)
	WorktreeExists(ctx context.Context, path string) bool
	BranchExists(ctx context.Context, branch string) bool
	WorktreeAttach(ctx context.Context, path, branch string) error
	RevParse(ctx context.Context, reference string) (string, error)
	CurrentBranch(ctx context.Context) (string, error)
	WorktreeAdd(ctx context.Context, path, branch, base string) error
	WorktreeRemove(ctx context.Context, path string) error
	DeleteBranch(ctx context.Context, name string, force bool) error
}

// AutomationGitHost isolates internal/automation from otto/internal/gitservice.
type AutomationGitHost interface {
	OpenWorktree(ctx context.Context, path string) AutomationGitWorktree
	ParseDiffStats(raw []byte) AutomationDiffStats
}

type neutralAutomationGitHost struct{}
type neutralAutomationGitWorktree struct{}

// NewNeutralAutomationGitHost fails closed with typed conflict errors when built-in
// Git is excluded, while leaving research-mode goal loops and scratch scheduled tasks intact.
func NewNeutralAutomationGitHost() AutomationGitHost { return neutralAutomationGitHost{} }

func (neutralAutomationGitHost) OpenWorktree(context.Context, string) AutomationGitWorktree {
	return neutralAutomationGitWorktree{}
}
func (neutralAutomationGitHost) ParseDiffStats([]byte) AutomationDiffStats {
	return AutomationDiffStats{}
}

func disabledAutomationGitErr() error {
	return core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}

func (neutralAutomationGitWorktree) Close() {}
func (neutralAutomationGitWorktree) ReadRawCapped(context.Context, []string, int) (AutomationRawOutput, error) {
	return AutomationRawOutput{}, disabledAutomationGitErr()
}
func (neutralAutomationGitWorktree) WorktreeExists(context.Context, string) bool { return false }
func (neutralAutomationGitWorktree) BranchExists(context.Context, string) bool   { return false }
func (neutralAutomationGitWorktree) WorktreeAttach(context.Context, string, string) error {
	return disabledAutomationGitErr()
}
func (neutralAutomationGitWorktree) RevParse(context.Context, string) (string, error) {
	return "", disabledAutomationGitErr()
}
func (neutralAutomationGitWorktree) CurrentBranch(context.Context) (string, error) {
	return "", disabledAutomationGitErr()
}
func (neutralAutomationGitWorktree) WorktreeAdd(context.Context, string, string, string) error {
	return disabledAutomationGitErr()
}
func (neutralAutomationGitWorktree) WorktreeRemove(context.Context, string) error {
	return disabledAutomationGitErr()
}
func (neutralAutomationGitWorktree) DeleteBranch(context.Context, string, bool) error {
	return disabledAutomationGitErr()
}
