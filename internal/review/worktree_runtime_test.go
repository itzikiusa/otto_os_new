//go:build otto_review_runtime && !otto_git_plugin_only

package review

import (
	"context"
	"os"
	"os/exec"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

// Root-executed only. Every command is against private repositories and private
// HOME/config; there is no commercial CLI, public forge or user checkout.
func reviewFixtureGit(t *testing.T, home, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, "config"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@invalid")
	b, e := c.CombinedOutput()
	if e != nil {
		t.Fatalf("private git %q: %v %s", args, e, b)
	}
	return strings.TrimSpace(string(b))
}
func TestSourceRuntimeForkMainChecksOutPRHead(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	upstream := filepath.Join(root, "upstream")
	must(t, os.Mkdir(upstream, 0700))
	g := func(d string, a ...string) string { return reviewFixtureGit(t, home, d, a...) }
	g(upstream, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(upstream, "f.txt"), []byte("base\n"), 0600))
	g(upstream, "add", ".")
	g(upstream, "commit", "-qm", "base")
	clone := filepath.Join(root, "clone")
	g(root, "clone", "-q", upstream, clone)
	g(clone, "checkout", "-q", "-b", "fork-main")
	must(t, os.WriteFile(filepath.Join(clone, "f.txt"), []byte("fork change\n"), 0600))
	g(clone, "commit", "-qam", "fork")
	head := g(clone, "rev-parse", "HEAD")
	g(clone, "checkout", "-q", "main")
	git := gitservice.New(clone, gitservice.Options{Environment: []string{"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}})
	defer git.Close()
	wt := MaterializePRWorktree(context.Background(), git, t.TempDir(), "R1", 7, ptr("main"), ptr(head[:12]), "-t", nil)
	if wt == nil {
		t.Fatal("no PR head checkout")
	}
	defer TeardownPRWorktree(context.Background(), git, *wt)
	if at := g(wt.Path, "rev-parse", "HEAD"); at != head {
		t.Fatal("reviewed origin/main rather than fork", at, head)
	}
}
func TestSourceRuntimeWorktreeTeardownDeletesOwnedPRRef(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	upstream := filepath.Join(root, "upstream")
	must(t, os.Mkdir(upstream, 0700))
	g := func(d string, a ...string) string { return reviewFixtureGit(t, home, d, a...) }
	g(upstream, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(upstream, "f.txt"), []byte("base\n"), 0600))
	g(upstream, "add", ".")
	g(upstream, "commit", "-qm", "base")
	g(upstream, "checkout", "-q", "-b", "pr")
	must(t, os.WriteFile(filepath.Join(upstream, "f.txt"), []byte("pr change\n"), 0600))
	g(upstream, "commit", "-qam", "pr")
	head := g(upstream, "rev-parse", "HEAD")
	g(upstream, "update-ref", "refs/pull/7/head", head)
	g(upstream, "checkout", "-q", "main")
	g(upstream, "branch", "-qD", "pr")
	clone := filepath.Join(root, "clone")
	g(root, "clone", "-q", upstream, clone)
	git := gitservice.New(clone, gitservice.Options{Environment: []string{"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}})
	defer git.Close()
	wt := MaterializePRWorktree(context.Background(), git, t.TempDir(), "R1", 7, nil, &head, "-r", nil)
	if wt == nil || wt.ReviewRef == nil || !strings.HasPrefix(*wt.ReviewRef, "refs/otto/pr-review/7-") {
		t.Fatal(wt)
	}
	if !strings.Contains(g(clone, "for-each-ref", "refs/otto/"), *wt.ReviewRef) {
		t.Fatal("owned ref missing")
	}
	TeardownPRWorktree(context.Background(), git, *wt)
	if refs := g(clone, "for-each-ref", "refs/otto/"); refs != "" {
		t.Fatal("owned ref left", refs)
	}
}
