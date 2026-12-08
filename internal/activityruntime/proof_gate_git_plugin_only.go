//go:build otto_git_plugin_only

package activityruntime

import (
	"context"
	"otto/internal/events"
	"otto/internal/proof"
	"otto/internal/state"
)

type ProofGateOptions struct {
	Lifecycle   context.Context
	Store       *state.Store
	Proof       *proof.Service
	GitHost     ProofGateGitHost
	Events      *events.Bus
	Environment []string
}

func (o ProofGateOptions) resolveGitHost(context.Context, []string) ProofGateGitHost {
	if !nilProofGateGitHost(o.GitHost) {
		return o.GitHost
	}
	return nil
}
