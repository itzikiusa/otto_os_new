//go:build !otto_git_plugin_only

package automation

import (
	"context"
	"otto/internal/gitservice"
)

type defaultAutomationGitHost struct{}
type localAutomationGitWorktree struct {
	local *gitservice.LocalGit
}

func automationGitHost() AutomationGitHost { return defaultAutomationGitHost{} }

func (defaultAutomationGitHost) OpenWorktree(ctx context.Context, path string) AutomationGitWorktree {
	return localAutomationGitWorktree{local: gitservice.New(path, gitservice.Options{Lifecycle: ctx})}
}

func (defaultAutomationGitHost) ParseDiffStats(raw []byte) AutomationDiffStats {
	parsed := gitservice.ParseDiff(raw, nil)
	var added, deleted uint32
	for _, file := range parsed.Files {
		if file.Added != nil {
			added += *file.Added
		}
		if file.Deleted != nil {
			deleted += *file.Deleted
		}
	}
	return AutomationDiffStats{FilesChanged: len(parsed.Files), Added: added, Deleted: deleted}
}

func (w localAutomationGitWorktree) Close() { w.local.Close() }
func (w localAutomationGitWorktree) ReadRawCapped(ctx context.Context, args []string, maximum int) (AutomationRawOutput, error) {
	out, err := w.local.ReadRawCapped(ctx, args, maximum)
	return AutomationRawOutput{Stdout: out.Stdout, ExitCode: out.ExitCode, Cut: out.Cut}, err
}
func (w localAutomationGitWorktree) WorktreeExists(ctx context.Context, path string) bool {
	return w.local.WorktreeExists(ctx, path)
}
func (w localAutomationGitWorktree) BranchExists(ctx context.Context, branch string) bool {
	return w.local.BranchExists(ctx, branch)
}
func (w localAutomationGitWorktree) WorktreeAttach(ctx context.Context, path, branch string) error {
	return w.local.WorktreeAttach(ctx, path, branch)
}
func (w localAutomationGitWorktree) RevParse(ctx context.Context, reference string) (string, error) {
	return w.local.RevParse(ctx, reference)
}
func (w localAutomationGitWorktree) CurrentBranch(ctx context.Context) (string, error) {
	return w.local.CurrentBranch(ctx)
}
func (w localAutomationGitWorktree) WorktreeAdd(ctx context.Context, path, branch, base string) error {
	return w.local.WorktreeAdd(ctx, path, branch, base)
}
func (w localAutomationGitWorktree) WorktreeRemove(ctx context.Context, path string) error {
	return w.local.WorktreeRemove(ctx, path)
}
func (w localAutomationGitWorktree) DeleteBranch(ctx context.Context, name string, force bool) error {
	return w.local.DeleteBranch(ctx, name, force)
}

func gcScheduledWorktrees(ctx context.Context, git *gitservice.LocalGit, id, dir string, keep int) {
	gcScheduledWorktreesWith(ctx, localAutomationGitWorktree{local: git}, id, dir, keep)
}
