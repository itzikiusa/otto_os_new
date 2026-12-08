//go:build !otto_git_plugin_only

package skilleval

import (
	"otto/internal/gitservice"
	"otto/internal/skillevalscore"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func attachEvalRuntimeTestGit(t *testing.T, db *state.Store, scoreOpts *skillevalscore.Options, runtimeOpts *RuntimeOptions) {
	t.Helper()
	gitOptions := gitservice.Options{GitBinary: filepath.Join(t.TempDir(), "unavailable-git")}
	gitStore := gitservice.NewStore(db)
	scoreOpts.Git = gitStore
	scoreOpts.GitOptions = gitOptions
	runtimeOpts.Git = gitStore
	runtimeOpts.GitOptions = gitOptions
}
