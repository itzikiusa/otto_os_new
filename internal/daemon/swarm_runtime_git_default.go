//go:build !otto_git_plugin_only

package daemon

import (
	"context"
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

func newDaemonSwarmRepoReader(_ *state.Store, git daemonGitStore) swarmhttp.RepoReader {
	return &daemonSwarmRepoReader{store: git}
}

type daemonSwarmRepoReader struct {
	store daemonGitStore
}

func (r *daemonSwarmRepoReader) UsesStore(s *state.Store) bool {
	return r != nil && r.store != nil && r.store.UsesStore(s)
}

func (r *daemonSwarmRepoReader) ListWorkspaceRepos(ctx context.Context, workspaceID string) ([]swarmhttp.RepoSummary, error) {
	rows, err := r.store.ListRepos(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]swarmhttp.RepoSummary, len(rows))
	for i := range rows {
		out[i] = swarmhttp.RepoSummary{ID: rows[i].ID, Name: rows[i].Name, Path: rows[i].Path}
	}
	return out, nil
}

func newDaemonSwarmRuntimeHostOptions(store *state.Store, o swarmHostOptions, svc *swarm.Service, controls *control.State, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, credentials secrets.SecretStore, transports *channels.Transports, dir string) swruntime.HostOptions {
	opts := swruntime.HostOptions{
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
		GitOptions:   o.GitOptions,
	}
	if o.NeutralGit {
		opts.GitHost = swruntime.NewNeutralSwarmGitHost()
	}
	return opts
}
