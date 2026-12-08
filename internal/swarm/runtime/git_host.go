package runtime

import (
	"context"
	"otto/internal/core"
	"reflect"
)

// SwarmMergeResult is the narrow merge result projection needed by swarm task merging.
type SwarmMergeResult struct {
	Status          string
	ConflictedFiles []string
	Note            *string
}

// SwarmGitWorktree narrows local Git operations used by swarm runtime worktree
// provisioning, shared-file detection, helper exclusion, and task branch merges.
type SwarmGitWorktree interface {
	Close()
	ChangedFiles(ctx context.Context, base string) ([]string, error)
	MergePreviewUpToDate(ctx context.Context, source, target string) (bool, error)
	MergeCommit(ctx context.Context, source, target string) (SwarmMergeResult, error)
	AbortMerge(ctx context.Context) error
	CurrentBranch(ctx context.Context) (string, error)
	WorktreeAddIfAbsent(ctx context.Context, path, branch, base string) (bool, error)
	RunRead(ctx context.Context, args []string) (string, error)
}

// SwarmGitHost opens local Git worktrees for swarm runtime operations without
// importing otto/internal/gitservice.
type SwarmGitHost interface {
	OpenWorktree(ctx context.Context, path string) SwarmGitWorktree
}

func nilSwarmGitHost(h SwarmGitHost) bool {
	if h == nil {
		return true
	}
	v := reflect.ValueOf(h)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}

type neutralSwarmGitHost struct{}
type neutralSwarmGitWorktree struct{}

// NewNeutralSwarmGitHost fails closed with typed conflict errors when built-in
// Git is disabled, allowing non-Git scratch swarm runs to operate normally.
func NewNeutralSwarmGitHost() SwarmGitHost { return neutralSwarmGitHost{} }

func (neutralSwarmGitHost) OpenWorktree(context.Context, string) SwarmGitWorktree {
	return neutralSwarmGitWorktree{}
}

func disabledSwarmGitErr() error {
	return core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}

func (neutralSwarmGitWorktree) Close() {}
func (neutralSwarmGitWorktree) ChangedFiles(context.Context, string) ([]string, error) {
	return nil, disabledSwarmGitErr()
}
func (neutralSwarmGitWorktree) MergePreviewUpToDate(context.Context, string, string) (bool, error) {
	return false, disabledSwarmGitErr()
}
func (neutralSwarmGitWorktree) MergeCommit(context.Context, string, string) (SwarmMergeResult, error) {
	return SwarmMergeResult{}, disabledSwarmGitErr()
}
func (neutralSwarmGitWorktree) AbortMerge(context.Context) error { return disabledSwarmGitErr() }
func (neutralSwarmGitWorktree) CurrentBranch(context.Context) (string, error) {
	return "", disabledSwarmGitErr()
}
func (neutralSwarmGitWorktree) WorktreeAddIfAbsent(context.Context, string, string, string) (bool, error) {
	return false, disabledSwarmGitErr()
}
func (neutralSwarmGitWorktree) RunRead(context.Context, []string) (string, error) {
	return "", disabledSwarmGitErr()
}
