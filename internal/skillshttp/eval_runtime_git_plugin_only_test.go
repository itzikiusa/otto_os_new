//go:build otto_git_plugin_only

package skillshttp

import (
	"otto/internal/skilleval"
	"otto/internal/skillevalscore"
	"otto/internal/state"
	"testing"
)

func attachEvalHTTPTestGit(t *testing.T, db *state.Store, scoreOpts *skillevalscore.Options, runtimeOpts *skilleval.RuntimeOptions) {
	t.Helper()
	scoreOpts.GitHost = skillevalscore.NewNeutralGitHost(db)
	runtimeOpts.GitHost = skilleval.NewNeutralEvalGitHost(db)
}
