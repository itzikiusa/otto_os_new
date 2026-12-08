//go:build otto_git_plugin_only

package daemon

import (
	"otto/internal/channels"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	swruntime "otto/internal/swarm/runtime"
	"otto/internal/swarmhttp"
)

func newDaemonSwarmRepoReader(store *state.Store, _ daemonGitStore) swarmhttp.RepoReader {
	return swarmhttp.NewNeutralRepoReader(store)
}

func newDaemonSwarmRuntimeHostOptions(store *state.Store, o swarmHostOptions, svc *swarm.Service, controls *control.State, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, credentials secrets.SecretStore, transports *channels.Transports, dir string) swruntime.HostOptions {
	return swruntime.HostOptions{
		PlannerPaths: o.PlannerPaths,
		Store:        store,
		Repository:   o.Repository,
		Service:      svc,
		Control:      controls,
		Manager:      manager,
		Turns:        o.Database.assistant.turns,
		Events:       bus,
		Providers:    providers,
		Secrets:      credentials,
		Transports:   transports,
		Orchestrator: o.Database.orchestrator.orchestrator,
		Library:      o.Library,
		Contexts:     o.Contexts,
		Products:     o.Product.repo,
		Usage:        o.Usage.engine,
		Budgets:      o.Usage.budgets,
		DataDir:      dir,
		Home:         o.Home,
		TempDir:      o.TempDir,
		LookupEnv:    o.LookupEnv,
		GitHost:      swruntime.NewNeutralSwarmGitHost(),
	}
}
