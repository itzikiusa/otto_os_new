//go:build otto_git_plugin_only

package proofhttp

import "otto/internal/state"

func defaultGitHost(*state.Store, SecretReader) GitHost {
	return NewNeutralGitHost()
}
