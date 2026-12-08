//go:build otto_git_plugin_only

package skillevalscore

import (
	"otto/internal/events"
	"otto/internal/proof"
	"otto/internal/skillrepo"
	"otto/internal/state"
)

type Options struct {
	Store   *state.Store
	Evals   *skillrepo.EvalsRepo
	Proof   *proof.Service
	GitHost GitHost
	Events  *events.Bus
}

func (o Options) resolveGitHost() GitHost {
	if !nilGitHost(o.GitHost) {
		return o.GitHost
	}
	return nil
}
