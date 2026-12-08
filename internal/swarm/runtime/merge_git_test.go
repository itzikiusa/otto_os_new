//go:build !otto_git_plugin_only

package runtime

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"otto/internal/gitcmd"
	"otto/internal/gitservice"
)

// Root-only: every command targets this test's new repository and private HOME.
// No existing checkout, installed provider, user profile, or system Git config is used.
func privateMergeGitFixture(t *testing.T) (context.Context, string, gitservice.Options) {
	t.Helper()
	if os.Getenv("OTTO_SWARM_TEST_GIT") != "1" {
		t.Skip("root-owned private git acceptance; set OTTO_SWARM_TEST_GIT=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	repo, home := t.TempDir(), t.TempDir()
	t.Logf("private merge fixture test_pid=%d started_utc=%s HOME=%q repo=%q", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano), home, repo)
	run := func(args ...string) {
		t.Helper()
		cmd := gitcmd.HardenedCommand(ctx, args...)
		cmd.Dir = repo
		gitcmd.TestHermetic(cmd)
		cmd.Env = append(cmd.Env, "HOME="+home)
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("private git %v: %v %s", args, e, out)
		}
	}
	commit := func(name, body, message string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(repo, name), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		run("add", ".")
		run("commit", "-qm", message)
	}
	// Exact branch/content topology of runtime/merge.rs's original regression.
	run("init", "-q", "-b", "integration")
	run("config", "user.email", "private@example.invalid")
	run("config", "user.name", "Private Fixture")
	commit("a.txt", "base\n", "base")
	run("checkout", "-qb", "conflicting")
	commit("a.txt", "theirs\n", "theirs")
	run("checkout", "-q", "integration")
	run("checkout", "-qb", "clean")
	commit("b.txt", "new\n", "clean")
	run("checkout", "-q", "integration")
	commit("a.txt", "ours\n", "ours")
	return ctx, repo, gitservice.Options{Environment: []string{"HOME=" + home, "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}}
}

// Preserves all original source assertions: conflict, exact file, clean next merge.
func TestMergeActualPrivateGitConflictDoesNotWedgeLaterMerge(t *testing.T) {
	ctx, repo, options := privateMergeGitFixture(t)
	options.Lifecycle = ctx
	git := gitservice.New(repo, options)
	defer git.Close()
	first, e := mergeOrBackOut(ctx, git, "conflicting", "integration")
	if e != nil {
		t.Fatal(e)
	}
	if first.Status != "conflicts" {
		t.Fatalf("first merge status=%q, want conflicts: %+v", first.Status, first)
	}
	if !reflect.DeepEqual(first.ConflictedFiles, []string{"a.txt"}) {
		t.Fatalf("conflicted files=%q, want [a.txt]", first.ConflictedFiles)
	}
	second, e := mergeOrBackOut(ctx, git, "clean", "integration")
	if e != nil {
		t.Fatal(e)
	}
	if second.Status != "merged" {
		t.Fatalf("clean next merge status=%q, want merged: %+v", second.Status, second)
	}
}

// A request detached with WithoutCancel must actually back out a conflict even
// when the same concrete LocalGit captured the canceled operation lifetime.
// This exercises the existing cleanup seam, without hooks or replacement Git.
func TestMergeActualPrivateGitCanceledLifecycleAbortAllowsNextMerge(t *testing.T) {
	ctx, repo, options := privateMergeGitFixture(t)
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	options.Lifecycle = life
	git := gitservice.New(repo, options)
	defer git.Close()
	first, e := git.Merge(life, "conflicting", "integration", "merge_commit", false)
	if e != nil {
		t.Fatal(e)
	}
	if first.Status != "conflicts" || !reflect.DeepEqual(first.ConflictedFiles, []string{"a.txt"}) {
		t.Fatalf("expected real a.txt conflict before cancellation: %+v", first)
	}
	if _, e = os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD")); e != nil {
		t.Fatalf("real conflict has no MERGE_HEAD: %v", e)
	}
	cancel()
	_, abortErr := git.AbortMerge(context.WithoutCancel(life))
	_, headErr := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD"))
	body, readErr := os.ReadFile(filepath.Join(repo, "a.txt"))
	if abortErr != nil || !os.IsNotExist(headErr) || readErr != nil || string(body) != "ours\n" {
		t.Fatalf("canceled-lifetime back-out failed: abort=%v MERGE_HEAD_stat=%v a.txt=%q read=%v; private repo=%q", abortErr, headErr, body, readErr, repo)
	}
	// A fresh correctly owned operation must be able to land the next source merge.
	options.Lifecycle = ctx
	next := gitservice.New(repo, options)
	defer next.Close()
	second, e := mergeOrBackOut(ctx, next, "clean", "integration")
	if e != nil {
		t.Fatal(e)
	}
	if second.Status != "merged" {
		t.Fatalf("clean next merge status=%q, want merged: %+v", second.Status, second)
	}
}
