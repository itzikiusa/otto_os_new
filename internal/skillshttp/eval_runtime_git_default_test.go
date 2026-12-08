//go:build !otto_git_plugin_only

package skillshttp

import (
	"otto/internal/gitservice"
	"otto/internal/skilleval"
	"otto/internal/skillevalscore"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func attachEvalHTTPTestGit(t *testing.T, db *state.Store, scoreOpts *skillevalscore.Options, runtimeOpts *skilleval.RuntimeOptions) {
	t.Helper()
	git := gitservice.NewStore(db)
	gitopts := gitservice.Options{GitBinary: filepath.Join(t.TempDir(), "unavailable-git")}
	scoreOpts.Git = git
	scoreOpts.GitOptions = gitopts
	runtimeOpts.Git = git
	runtimeOpts.GitOptions = gitopts
}
