//go:build otto_git_plugin_only

package daemon

import (
	"context"
	"otto/internal/activityruntime"
	"otto/internal/state"
)

func newDaemonActivityProofGateOptions(parent context.Context, store *state.Store, o activityFullOptions) activityruntime.ProofGateOptions {
	return activityruntime.ProofGateOptions{
		Lifecycle:   parent,
		Store:       store,
		Proof:       o.Proof,
		GitHost:     activityruntime.NewNeutralProofGateGitHost(store),
		Events:      o.Events,
		Environment: o.Environment,
	}
}
