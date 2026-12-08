//go:build !otto_git_plugin_only

package skilleval

import (
	"context"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/skillevalscore"
	"otto/internal/skillrepo"
	"otto/internal/sourcetemp"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
)

type RuntimeOptions struct {
	Store                     *state.Store
	Evals                     *skillrepo.EvalsRepo
	Golden                    *skillrepo.GoldenTasksRepo
	Matrices                  *skillrepo.MatricesRepo
	Workspaces                *workspaces.Repo
	Roles                     *access.RoleChecker
	Manager                   *sessionmanager.Manager
	Turns                     *agentrun.Service
	Orchestrator              *orchestrator.Orchestrator
	Registry                  *meta.Registry
	Resolver                  *providerresolve.Resolver
	Library                   *contextengine.Library
	Trust                     *sessionmanager.TrustStore
	Scoring                   *skillevalscore.Service
	Proof                     *proof.Service
	Events                    *events.Bus
	Git                       *gitservice.Store
	GitOptions                gitservice.Options
	GitHost                   EvalGitHost
	Home, TempDir, ScratchDir string
	Roots                     transcript.RootsEnv
	TempRoots                 *sourcetemp.Roots // captured standard OS and UTF-8 result-file roots; nil preserves TempDir override
	ProviderHome              *string           // captured HOME; nil retains source missing-environment behavior
}

type gitServiceEvalHost struct {
	store   *gitservice.Store
	options gitservice.Options
}

func (o RuntimeOptions) resolveGitHost() EvalGitHost {
	if !nilEvalGitHost(o.GitHost) {
		return o.GitHost
	}
	if o.Git == nil {
		return nil
	}
	return gitServiceEvalHost{store: o.Git, options: o.GitOptions}
}

func (h gitServiceEvalHost) UsesStore(store *state.Store) bool {
	return h.store != nil && h.store.UsesStore(store)
}

func (h gitServiceEvalHost) ResolveRepoForCWD(ctx context.Context, workspaceID, cwd string) (*string, error) {
	return h.store.ResolveRepoForCWD(ctx, workspaceID, cwd)
}

func (h gitServiceEvalHost) DiffHeadCapped(ctx context.Context, path string, maxBytes int) (string, bool, error) {
	git := gitservice.New(path, h.options)
	defer git.Close()
	head := "HEAD"
	return git.DiffTextCapped(ctx, &head, maxBytes)
}

func (h gitServiceEvalHost) WorkingDiffWithUntrackedCapped(ctx context.Context, path string, maxBytes int) (string, bool, error) {
	opts := h.options
	opts.Lifecycle = ctx
	git := gitservice.New(path, opts)
	defer git.Close()
	return git.WorkingDiffWithUntrackedCapped(ctx, maxBytes)
}
