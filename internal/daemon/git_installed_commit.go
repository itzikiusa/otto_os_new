//go:build (darwin || linux) && !otto_git_plugin_only

package daemon

import (
	"context"
	"os"
	"path/filepath"

	"otto/internal/gitservice"
	"otto/internal/spa"
)

func installedGitCommit(packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool)) gitservice.InstalledCommit {
	repo, _ := lookup("OTTO_GIT_COMMIT_PREVIEW_REPO")
	if packages == nil || !filepath.IsAbs(repo) || filepath.Clean(repo) != repo {
		return nil
	}
	dotGit := filepath.Join(repo, ".git")
	return func(ctx context.Context, git *gitservice.LocalGit, req gitservice.InstalledCommitReq) (string, bool, error) {
		if git.Path() != repo || ctx.Err() != nil {
			return "", false, nil
		}
		physical, err := filepath.EvalSymlinks(repo)
		if err != nil || physical != repo {
			return "", false, nil
		}
		before, err := os.Lstat(repo)
		if err != nil || !before.IsDir() {
			return "", false, nil
		}
		beforeGit, err := os.Lstat(dotGit)
		if err != nil || !beforeGit.IsDir() {
			return "", false, nil
		}
		if _, err := os.Lstat(filepath.Join(dotGit, "index.lock")); !os.IsNotExist(err) {
			return "", false, nil
		}
		if _, err := os.Lstat(filepath.Join(dotGit, "HEAD.lock")); !os.IsNotExist(err) {
			return "", false, nil
		}
		if !git.AllowsInstalledCommit(ctx, req.Sign) {
			return "", false, nil
		}
		if _, ok := packages.ResolveActive("git"); !ok || ctx.Err() != nil {
			return "", false, nil
		}
		worker, ok := packages.TryCachedGitHistoryWorker(gitHistoryWorkerPin)
		if !ok {
			return "", false, nil
		}
		return git.RunInstalledCommit(worker.Executable(), func() bool {
			after, err := os.Lstat(repo)
			if err != nil || !os.SameFile(before, after) {
				return false
			}
			afterGit, err := os.Lstat(dotGit)
			return err == nil && os.SameFile(beforeGit, afterGit) && worker.RecheckForLaunch()
		}, req)
	}
}
