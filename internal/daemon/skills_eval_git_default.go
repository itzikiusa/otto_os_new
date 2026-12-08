//go:build !otto_git_plugin_only

package daemon

import (
	"otto/internal/access"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/skilleval"
	"otto/internal/skillevalscore"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func newDaemonSkillEvalScoreOptions(store *state.Store, evals *skillrepo.EvalsRepo, bus *events.Bus, o skillsEvalHostOptions) skillevalscore.Options {
	return skillevalscore.Options{
		Store:      store,
		Evals:      evals,
		Proof:      o.Proof,
		Git:        o.Git,
		Events:     bus,
		GitOptions: o.GitOptions,
	}
}

func newDaemonSkillEvalRuntimeOptions(store *state.Store, owner *skillsEvalRuntime, manager *sessionmanager.Manager, providers *meta.Registry, resolver *providerresolve.Resolver, bus *events.Bus, o skillsEvalHostOptions) skilleval.RuntimeOptions {
	return skilleval.RuntimeOptions{
		Store:        store,
		Evals:        owner.evals,
		Golden:       owner.golden,
		Matrices:     owner.matrices,
		Workspaces:   workspaces.New(store),
		Roles:        access.NewRoleChecker(store),
		Manager:      manager,
		Turns:        o.Database.assistant.turns,
		Orchestrator: o.Database.orchestrator.orchestrator,
		Registry:     providers,
		Resolver:     resolver,
		Library:      o.Library,
		Trust:        o.Trust,
		Scoring:      owner.scoring,
		Proof:        o.Proof,
		Events:       bus,
		Git:          o.Git,
		GitOptions:   o.GitOptions,
		Home:         o.Home,
		TempDir:      o.TempDir,
		TempRoots:    o.TempRoots,
		ScratchDir:   o.ScratchDir,
		Roots:        o.Roots,
		ProviderHome: o.ProviderHome,
	}
}
