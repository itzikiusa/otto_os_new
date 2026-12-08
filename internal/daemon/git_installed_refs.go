//go:build (darwin || linux) && !otto_git_plugin_only

package daemon

import (
	"context"
	"os"
	"path/filepath"

	"otto/internal/gitservice"
	"otto/internal/spa"
)

func installedGitLocalRefs(packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool)) gitservice.InstalledLocalRefs {
	repo, _ := lookup("OTTO_GIT_REFS_PREVIEW_REPO")
	if packages == nil || !filepath.IsAbs(repo) || filepath.Clean(repo) != repo {
		return nil
	}
	dotGit := filepath.Join(repo, ".git")
	return func(ctx context.Context, git *gitservice.LocalGit, req gitservice.InstalledLocalRefReq) (bool, error) {
		if git.Path() != repo || ctx.Err() != nil {
			return false, nil
		}
		physical, err := filepath.EvalSymlinks(repo)
		if err != nil || physical != repo {
			return false, nil
		}
		before, err := os.Lstat(repo)
		if err != nil || !before.IsDir() {
			return false, nil
		}
		beforeGit, err := os.Lstat(dotGit)
		if err != nil || !beforeGit.IsDir() {
			return false, nil
		}
		creatingTag := req.Operation == "create_tag" || req.Operation == "create_annotated_tag"
		if !git.AllowsInstalledLocalRefs(ctx, creatingTag) {
			return false, nil
		}
		if _, ok := packages.ResolveActive("git"); !ok || ctx.Err() != nil {
			return false, nil
		}
		worker, ok := packages.TryCachedGitHistoryWorker(gitHistoryWorkerPin)
		if !ok {
			return false, nil
		}
		return git.RunInstalledLocalRef(worker.Executable(), func() bool {
			after, err := os.Lstat(repo)
			if err != nil || !os.SameFile(before, after) {
				return false
			}
			afterGit, err := os.Lstat(dotGit)
			return err == nil && os.SameFile(beforeGit, afterGit) && worker.RecheckForLaunch()
		}, req)
	}
}
