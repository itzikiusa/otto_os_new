//go:build otto_git_plugin_only

package skilleval

import (
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/events"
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
	GitHost                   EvalGitHost
	Home, TempDir, ScratchDir string
	Roots                     transcript.RootsEnv
	TempRoots                 *sourcetemp.Roots // captured standard OS and UTF-8 result-file roots; nil preserves TempDir override
	ProviderHome              *string           // captured HOME; nil retains source missing-environment behavior
}

func (o RuntimeOptions) resolveGitHost() EvalGitHost {
	if !nilEvalGitHost(o.GitHost) {
		return o.GitHost
	}
	return nil
}
