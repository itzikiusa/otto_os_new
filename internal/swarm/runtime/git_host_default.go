//go:build !otto_git_plugin_only

package runtime

import (
	"context"
	"otto/internal/agentrun"
	"otto/internal/channels"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	"otto/internal/swarmrepo"
	"otto/internal/usage"
	"otto/internal/usage/budget"
)

type HostOptions struct {
	PlannerPaths           *product.PlannerPaths
	Store                  *state.Store
	Repository             *swarmrepo.Repository
	Service                *swarm.Service
	Control                *control.State
	Manager                *sessionmanager.Manager
	Turns                  *agentrun.Service
	Events                 *events.Bus
	Providers              *meta.Registry
	Secrets                secrets.SecretStore
	Transports             *channels.Transports
	Orchestrator           *orchestrator.Orchestrator
	Library                *contextengine.Library
	Contexts               *contextengine.Engine
	Products               *productrepo.Repository
	Usage                  *usage.Engine
	Budgets                *budget.Service
	DataDir, Home, TempDir string
	LookupEnv              func(string) (string, bool)
	GitOptions             gitservice.Options
	GitHost                SwarmGitHost
}

type localSwarmGitHost struct {
	options gitservice.Options
}

type localSwarmGitWorktree struct {
	local *gitservice.LocalGit
}

func (o HostOptions) resolveGitHost() SwarmGitHost {
	if !nilSwarmGitHost(o.GitHost) {
		return o.GitHost
	}
	return localSwarmGitHost{options: o.GitOptions}
}

func (h localSwarmGitHost) OpenWorktree(ctx context.Context, path string) SwarmGitWorktree {
	options := h.options
	options.Lifecycle = ctx
	return localSwarmGitWorktree{local: gitservice.New(path, options)}
}

func (w localSwarmGitWorktree) Close() { w.local.Close() }
func (w localSwarmGitWorktree) ChangedFiles(ctx context.Context, base string) ([]string, error) {
	return w.local.ChangedFiles(ctx, base)
}
func (w localSwarmGitWorktree) MergePreviewUpToDate(ctx context.Context, source, target string) (bool, error) {
	preview, err := w.local.MergePreview(ctx, source, target)
	if err != nil {
		return false, err
	}
	return preview.UpToDate, nil
}
func (w localSwarmGitWorktree) MergeCommit(ctx context.Context, source, target string) (SwarmMergeResult, error) {
	res, err := w.local.Merge(ctx, source, target, "merge_commit", false)
	if err != nil {
		return SwarmMergeResult{}, err
	}
	return SwarmMergeResult{Status: res.Status, ConflictedFiles: res.ConflictedFiles, Note: res.Note}, nil
}
func (w localSwarmGitWorktree) AbortMerge(ctx context.Context) error {
	_, err := w.local.AbortMerge(ctx)
	return err
}
func (w localSwarmGitWorktree) CurrentBranch(ctx context.Context) (string, error) {
	return w.local.CurrentBranch(ctx)
}
func (w localSwarmGitWorktree) WorktreeAddIfAbsent(ctx context.Context, path, branch, base string) (bool, error) {
	return w.local.WorktreeAddIfAbsent(ctx, path, branch, base)
}
func (w localSwarmGitWorktree) RunRead(ctx context.Context, args []string) (string, error) {
	return w.local.RunRead(ctx, args)
}

func mergeOrBackOut(ctx context.Context, git *gitservice.LocalGit, source, target string) (gitservice.MergeResult, error) {
	res, err := mergeOrBackOutWith(ctx, localSwarmGitWorktree{local: git}, source, target)
	return gitservice.MergeResult{Status: res.Status, ConflictedFiles: res.ConflictedFiles, Note: res.Note}, err
}
