//go:build (darwin || linux) && !otto_git_plugin_only

package daemon

import (
	"context"
	"os"
	"path/filepath"

	"otto/internal/gitservice"
	"otto/internal/spa"
)

func installedGitDiff(life context.Context, packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool)) gitservice.InstalledDiffRead {
	repo, _ := lookup("OTTO_GIT_DIFF_PREVIEW_REPO")
	if packages == nil || !filepath.IsAbs(repo) || filepath.Clean(repo) != repo {
		return nil
	}
	dotGit := filepath.Join(repo, ".git")
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, saved string, target gitservice.DiffTarget, options gitservice.DiffOptions) (gitservice.DiffResponse, bool) {
		if saved != repo || ctx.Err() != nil || life.Err() != nil {
			return gitservice.DiffResponse{}, false
		}
		select {
		case permit <- struct{}{}:
		default:
			return gitservice.DiffResponse{}, false
		}
		attempt, cancel := context.WithTimeout(ctx, gitHistoryWorkerWait)
		stopLife := context.AfterFunc(life, cancel)
		defer func() {
			stopLife()
			cancel()
		}()
		type result struct {
			diff gitservice.DiffResponse
			ok   bool
		}
		done := make(chan result, 1)
		go func() {
			var out result
			defer func() {
				<-permit
				done <- out
			}()
			physical, err := filepath.EvalSymlinks(repo)
			if err != nil || physical != repo {
				return
			}
			before, err := os.Lstat(repo)
			if err != nil || !before.IsDir() {
				return
			}
			beforeGit, err := os.Lstat(dotGit)
			if err != nil || !beforeGit.IsDir() {
				return
			}
			if _, ok := packages.ResolveActive("git"); !ok || attempt.Err() != nil {
				return
			}
			worker, ok := packages.TryCachedGitHistoryWorker(gitHistoryWorkerPin)
			if !ok {
				return
			}
			sameRepo := func() bool {
				after, err := os.Lstat(repo)
				if err != nil || !os.SameFile(before, after) {
					return false
				}
				afterGit, err := os.Lstat(dotGit)
				return err == nil && os.SameFile(beforeGit, afterGit)
			}
			selectionCurrent := func() bool { return sameRepo() && worker.RecheckForLaunch() }
			diff, ok := gitservice.RunInstalledDiff(attempt, worker.Executable(), selectionCurrent, repo, target, options)
			if ok && attempt.Err() == nil && selectionCurrent() {
				out = result{diff: diff, ok: true}
			}
		}()
		select {
		case out := <-done:
			return out.diff, out.ok && attempt.Err() == nil
		case <-attempt.Done():
			return gitservice.DiffResponse{}, false
		}
	}
}
