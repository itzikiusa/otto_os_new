//go:build (darwin || linux) && !otto_git_plugin_only

package daemon

import (
	"context"
	"os"
	"path/filepath"

	"otto/internal/gitservice"
	"otto/internal/spa"
)

func installedGitHistory(life context.Context, packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool)) gitservice.InstalledHistoryRead {
	repo, _ := lookup("OTTO_GIT_HISTORY_PREVIEW_REPO")
	if packages == nil || !filepath.IsAbs(repo) || filepath.Clean(repo) != repo {
		return nil
	}
	dotGit := filepath.Join(repo, ".git")
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, saved string, options gitservice.LogOptions) ([]gitservice.CommitInfo, bool) {
		if saved != repo || ctx.Err() != nil || life.Err() != nil {
			return nil, false
		}
		select {
		case permit <- struct{}{}:
		default:
			return nil, false
		}
		attempt, cancel := context.WithTimeout(ctx, gitHistoryWorkerWait)
		stop := context.AfterFunc(life, cancel)
		defer stop()
		defer cancel()
		done := make(chan []gitservice.CommitInfo, 1)
		go func() {
			var rows []gitservice.CommitInfo
			defer func() {
				<-permit
				done <- rows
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
			selectionCurrent := func() bool {
				return sameRepo() && worker.RecheckForLaunch()
			}
			result, ok := gitservice.RunInstalledHistory(attempt, worker.Executable(), selectionCurrent, repo, options)
			if ok && attempt.Err() == nil && selectionCurrent() {
				rows = result
			}
		}()
		select {
		case rows := <-done:
			return rows, rows != nil && attempt.Err() == nil
		case <-attempt.Done():
			return nil, false
		}
	}
}
