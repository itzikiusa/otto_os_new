//go:build runwithotto_runtime && (darwin || linux) && !otto_git_plugin_only

package runwithotto

// Coordinator-only private real Git fixtures. These preserve the source
// run_pr_proof.rs assertions; none access a saved repository or real forge.
import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"otto/internal/orderedjson"
)

func runGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(cmd)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}
func runGitRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	runGit(t, root, "config", "user.name", "Fixture")
	runGit(t, root, "config", "user.email", "fixture@example.invalid")
	return root
}
func runWrite(t *testing.T, root, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func runKind(t *testing.T, err error, kind core.Kind) {
	t.Helper()
	var p core.Error
	if !errors.As(err, &p) || p.Kind != kind {
		t.Fatal("unexpected error kind", kind, err)
	}
}
func TestSourceOpenPRRejectsChangedWorktreeAndCommitWithoutMutatingEither(t *testing.T) {
	s, _, run, pack := runFixture(t)
	ctx := context.Background()
	root := runGitRepo(t)
	runWrite(t, root, "app.txt", "proven\n")
	runGit(t, root, "add", "app.txt")
	runGit(t, root, "commit", "-qm", "fixture")
	base := runGit(t, root, "rev-parse", "HEAD")
	runWrite(t, root, "app.txt", "reviewed change\n")
	runGit(t, root, "commit", "-qam", "reviewed")
	head := runGit(t, root, "rev-parse", "HEAD")
	if err := s.repo.SetFields(ctx, run.ID, Patch{WorktreePath: &root}); err != nil {
		t.Fatal(err)
	}
	if err := s.o.Proof.Repository().Waive(ctx, pack.ID, "root", "Explicit test exception"); err != nil {
		t.Fatal(err)
	}
	git := s.git(root)
	defer git.Close()
	if _, err := s.o.Proof.AssembleDiff(ctx, pack, git, &base); err != nil {
		t.Fatal(err)
	}
	artifacts, err := s.o.Proof.Repository().ListArtifactsMeta(ctx, pack.ID)
	if err != nil {
		t.Fatal(err)
	}
	matches := false
	for _, a := range artifacts {
		if metadata, ok := a.Metadata.(*orderedjson.Object); ok {
			v, _ := metadata.Get("head_commit")
			matches = matches || v == head
		}
	}
	if !matches {
		t.Fatal("actual proof head missing")
	}
	runWrite(t, root, ".mcp.json", "{}")
	_, err = s.OpenPR(ctx, run.ID)
	runKind(t, err, core.Internal)
	runWrite(t, root, "app.txt", "unreviewed\n")
	_, err = s.OpenPR(ctx, run.ID)
	runKind(t, err, core.Conflict)
	if got := runGit(t, root, "rev-parse", "HEAD"); got != head {
		t.Fatal("gate changed HEAD", got, head)
	}
	if got := runGit(t, root, "diff", "--cached"); got != "" {
		t.Fatal("gate must not stage changes", got)
	}
	runGit(t, root, "add", "app.txt")
	runGit(t, root, "commit", "-qm", "later edit")
	later := runGit(t, root, "rev-parse", "HEAD")
	_, err = s.OpenPR(ctx, run.ID)
	runKind(t, err, core.Conflict)
	if got := runGit(t, root, "rev-parse", "HEAD"); got != later {
		t.Fatal(got, later)
	}
	if _, err = s.o.Proof.AssembleDiff(ctx, pack, git, &base); err != nil {
		t.Fatal(err)
	}
	repo, err := s.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: run.WorkspaceID, Name: "Local fixture", Path: root})
	if err != nil {
		t.Fatal(err)
	}
	branch := runGit(t, root, "branch", "--show-current")
	raw, _ := json.Marshal(map[string]string{"title": "Fixture", "description": "Local only", "source_branch": branch, "target_branch": "main"})
	valid := string(raw)
	if err = s.repo.SetFields(ctx, run.ID, Patch{RepoID: &repo.ID, PRDraftJSON: &valid}); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.repo.Get(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	proved, provedBranch, err := s.CheckProofRevision(ctx, fresh)
	if err != nil || proved != later || provedBranch != branch {
		t.Fatal(proved, provedBranch, err)
	}
	wrongRaw, _ := json.Marshal(map[string]string{"title": "Fixture", "description": "Local only", "source_branch": "unproved-other-branch", "target_branch": "main"})
	wrong := string(wrongRaw)
	if err = s.repo.SetFields(ctx, run.ID, Patch{PRDraftJSON: &wrong}); err != nil {
		t.Fatal(err)
	}
	_, err = s.OpenPR(ctx, run.ID)
	runKind(t, err, core.Conflict)
	if err = s.repo.SetFields(ctx, run.ID, Patch{PRDraftJSON: &valid}); err != nil {
		t.Fatal(err)
	}
	_, err = s.OpenPR(ctx, run.ID)
	runKind(t, err, core.Upstream)
	fresh, err = s.repo.Get(ctx, run.ID)
	if err != nil || fresh.PRURL != nil {
		t.Fatal("push failure was hidden", fresh.PRURL, err)
	}
}
func TestSourceProvisioningReplayPreservesBaseBeforeWorktreeSideEffects(t *testing.T) {
	s, _, run, _ := runFixture(t)
	ctx := context.Background()
	root := runGitRepo(t)
	runWrite(t, root, "app", "A")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-qm", "A")
	a := runGit(t, root, "rev-parse", "HEAD")
	repo, err := s.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: run.WorkspaceID, Name: "replay", Path: root})
	if err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(s.o.DataDir, "otto-runs", run.ID, "work")
	if err = os.MkdirAll(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	runWrite(t, blocked, "obstruction", "fixture")
	if _, _, _, err = s.ProvisionWorktree(ctx, run, repo); err == nil {
		t.Fatal("obstruction accepted")
	}
	fresh, err := s.repo.Get(ctx, run.ID)
	if err != nil || fresh.BaseCommit == nil || *fresh.BaseCommit != a {
		t.Fatal("base not durable before side effect", fresh.BaseCommit, err)
	}
	if err = os.Remove(filepath.Join(blocked, "obstruction")); err != nil {
		t.Fatal(err)
	}
	_, worktree, base, err := s.ProvisionWorktree(ctx, run, repo)
	if err != nil || base != a {
		t.Fatal(base, err)
	}
	fresh, err = s.repo.Get(ctx, run.ID)
	if err != nil || fresh.BaseCommit == nil || *fresh.BaseCommit != a {
		t.Fatal(fresh.BaseCommit, err)
	}
	runWrite(t, root, "app", "B")
	runGit(t, root, "commit", "-qam", "B")
	_, same, replay, err := s.ProvisionWorktree(ctx, run, repo)
	if err != nil || same != worktree || replay != a {
		t.Fatal(same, replay, err)
	}
	if got := runGit(t, worktree, "rev-parse", "HEAD"); got != a {
		t.Fatal(got, a)
	}
	runGit(t, root, "worktree", "remove", worktree)
	_, recreated, replay, err := s.ProvisionWorktree(ctx, run, repo)
	if err != nil || replay != a {
		t.Fatal(replay, err)
	}
	if got := runGit(t, recreated, "rev-parse", "HEAD"); got != a {
		t.Fatal(got, a)
	}
}
func TestSourceCanceledSlowWorktreeAddRemainsOwnedUntilRemoval(t *testing.T) {
	s, _, run, _ := runFixture(t)
	ctx := context.Background()
	root := runGitRepo(t)
	runWrite(t, root, "a.txt", "x\n")
	runGit(t, root, "add", "a.txt")
	runGit(t, root, "commit", "-qm", "init")
	base := runGit(t, root, "rev-parse", "HEAD")
	shim := filepath.Join(t.TempDir(), "slow-git")
	marker := filepath.Join(t.TempDir(), "started")
	// The marker proves the detached write actually started before canceling.
	script := "#!/bin/sh\nfor a in \"$@\"; do if [ \"$a\" = add ]; then printf x > '" + marker + "'; sleep 1; fi; done\nexec /usr/bin/git \"$@\"\n"
	if err := os.WriteFile(shim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s.o.GitOptions.GitBinary = shim
	worktree := filepath.Join(s.o.DataDir, "otto-runs", run.ID, "work")
	stage, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() { result <- s.addWorktreeGuarded(stage, run.ID, root, worktree, "otto-run/"+run.ID, base) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("slow add never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !s.AwaitProvisioning(ctx, run.ID, 20*time.Second) {
		t.Fatal("provisioning did not join")
	}
	git := s.git(root)
	defer git.Close()
	if err := git.WorktreeRemove(ctx, worktree); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(worktree); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("late checkout survived cancellation", err)
	}
	if git.WorktreeExists(ctx, worktree) {
		t.Fatal("removed worktree remains registered")
	}
}
