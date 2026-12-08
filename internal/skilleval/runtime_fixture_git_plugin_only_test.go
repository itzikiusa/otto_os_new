//go:build otto_git_plugin_only

package skilleval

import (
	"otto/internal/skillevalscore"
	"otto/internal/state"
	"testing"
)

func attachEvalRuntimeTestGit(t *testing.T, db *state.Store, scoreOpts *skillevalscore.Options, runtimeOpts *RuntimeOptions) {
	t.Helper()
	scoreOpts.GitHost = skillevalscore.NewNeutralGitHost(db)
	runtimeOpts.GitHost = NewNeutralEvalGitHost(db)
}
