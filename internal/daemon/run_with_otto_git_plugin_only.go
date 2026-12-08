//go:build otto_git_plugin_only

package daemon

import (
	"context"
	"otto/internal/proof"
	"otto/internal/runwithotto"
	"otto/internal/secrets"
	"otto/internal/state"
)

func newDaemonRunWithOttoOptions(store *state.Store, p *proof.Service, sec secrets.SecretStore, dir string, ctx context.Context, _ runHostOptions) runwithotto.Options {
	return runwithotto.Options{
		Store:     store,
		Proof:     p,
		Secrets:   sec,
		DataDir:   dir,
		GitHost:   runwithotto.NewNeutralRunGitHost(),
		Lifecycle: ctx,
	}
}
