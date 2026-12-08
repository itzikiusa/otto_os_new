//go:build otto_git_plugin_only

package runtime

import (
	"otto/internal/agentrun"
	"otto/internal/channels"
	"otto/internal/contextengine"
	"otto/internal/events"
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
	GitHost                SwarmGitHost
}

func (o HostOptions) resolveGitHost() SwarmGitHost {
	if !nilSwarmGitHost(o.GitHost) {
		return o.GitHost
	}
	return NewNeutralSwarmGitHost()
}
