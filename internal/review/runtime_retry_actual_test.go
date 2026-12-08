//go:build otto_review_runtime && otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
	"time"
)

// Root-only actual Git: retry must use the persisted reviewed revision even
// after the user's branch advances. Local retries deliberately retain the
// original checkout and do not rewind the person's new commits.
func TestSourceRuntimeRetryUsesRecordedPRHeadButKeepsLocalCheckout(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	git := func(args ...string) string { return reviewFixtureGit(t, r.o.Home, q.RepoPath, args...) }
	git("init", "-q", "-b", "main")
	file := filepath.Join(q.RepoPath, "a.rs")
	must(t, os.WriteFile(file, []byte("old source\n"), 0600))
	git("add", ".")
	git("commit", "-qm", "recorded revision")
	recorded := git("rev-parse", "HEAD")
	must(t, os.WriteFile(file, []byte("new source\n"), 0600))
	git("commit", "-qam", "newer unrelated checkout")
	advanced := git("rev-parse", "HEAD")
	r.o.GitOptions = gitservice.Options{Environment: []string{"HOME=" + r.o.Home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}}
	repo, e := r.o.GitStore.GetRepo(ctx, q.RepoID)
	must(t, e)
	must(t, r.o.Reviews.SetRunContext(ctx, q.ReviewID, RunContext{SourceBranch: ptr("main"), Cwd: &q.RepoPath, HeadSHA: &recorded}))
	wt, e := r.retryCheckout(ctx, repo, q.ReviewID, 7, "-recorded", reviewPRServices(t, r))
	must(t, e)
	if wt == nil || wt.Branch == "" {
		t.Fatal("no isolated original revision", wt)
	}
	if got := reviewFixtureGit(t, r.o.Home, wt.Path, "rev-parse", "HEAD"); got != recorded {
		t.Fatal("retry substituted latest head", got, recorded)
	}
	if got := git("rev-parse", "HEAD"); got != advanced {
		t.Fatal("retry mutated person checkout", got, advanced)
	}
	r.releaseRetryCheckout(repo, wt)
	if _, e := os.Stat(wt.Path); !os.IsNotExist(e) {
		t.Fatal("owned retry checkout retained", e)
	}
	// Source canonicalization recognizes the recorded local alias even though
	// its HEAD moved; this is borrowed, so retirement must never remove it.
	alias := filepath.Join(t.TempDir(), "recorded-alias")
	must(t, os.Symlink(q.RepoPath, alias))
	must(t, r.o.Reviews.SetRunContext(ctx, q.ReviewID, RunContext{SourceBranch: ptr("main"), Cwd: &alias, HeadSHA: &recorded}))
	wt, e = r.retryCheckout(ctx, repo, q.ReviewID, 0, "-local", reviewPRServices(t, r))
	must(t, e)
	if wt == nil || wt.Path != alias || wt.Branch != "" {
		t.Fatal("local original checkout replaced", wt)
	}
	r.releaseRetryCheckout(repo, wt)
	if _, e := os.Stat(alias); e != nil {
		t.Fatal("borrowed checkout retired", e)
	}
}
