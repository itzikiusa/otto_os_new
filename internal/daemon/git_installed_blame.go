//go:build (darwin || linux) && !otto_git_plugin_only

package daemon

import (
	"context"
	"os"
	"path/filepath"

	"otto/internal/gitservice"
	"otto/internal/spa"
)

func installedGitBlame(life context.Context, packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool)) gitservice.InstalledBlameRead {
	repo, _ := lookup("OTTO_GIT_BLAME_PREVIEW_REPO")
	if packages == nil || !filepath.IsAbs(repo) || filepath.Clean(repo) != repo {
		return nil
	}
	dotGit := filepath.Join(repo, ".git")
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, saved, file, rev string) (gitservice.BlameResponse, bool) {
		if saved != repo || ctx.Err() != nil || life.Err() != nil {
			return gitservice.BlameResponse{}, false
		}
		select {
		case permit <- struct{}{}:
		default:
			return gitservice.BlameResponse{}, false
		}
		attempt, cancel := context.WithTimeout(ctx, gitHistoryWorkerWait)
		stopLife := context.AfterFunc(life, cancel)
		defer func() {
			stopLife()
			cancel()
		}()
		type result struct {
			blame gitservice.BlameResponse
			ok    bool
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
			blame, ok := gitservice.RunInstalledBlame(attempt, worker.Executable(), selectionCurrent, repo, file, rev)
			if ok && attempt.Err() == nil && selectionCurrent() {
				out = result{blame: blame, ok: true}
			}
		}()
		select {
		case out := <-done:
			return out.blame, out.ok && attempt.Err() == nil
		case <-attempt.Done():
			return gitservice.BlameResponse{}, false
		}
	}
}
