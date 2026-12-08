package gitservice

import (
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscardKeepsIndexAndLiteralPathsAndRejectsStaleSelection(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	for _, path := range []string{"app/[id]/page.tsx", "app/d/page.tsx"} {
		writeFixture(t, root, path, "base\n")
	}
	commitFixture(t, git, "app/[id]/page.tsx", "app/d/page.tsx")
	writeFixture(t, root, "app/[id]/page.tsx", "staged\n")
	if err := git.Stage(ctx, []string{"app/[id]/page.tsx"}); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "app/[id]/page.tsx", "unstaged\n")
	writeFixture(t, root, "app/d/page.tsx", "other\n")
	if err := git.Discard(ctx, []string{"app/[id]/page.tsx"}, true); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "app/[id]/page.tsx")); string(data) != "staged\n" {
		t.Fatalf("worktree=%q", data)
	}
	if data := fixtureGit(t, root, "show", ":app/[id]/page.tsx"); data != "staged" {
		t.Fatalf("index=%q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "app/d/page.tsx")); string(data) != "other\n" {
		t.Fatal("discard matched another literal path")
	}
	if err := git.Discard(ctx, []string{"app/[id]/page.tsx"}, false); err != nil {
		t.Fatal(err)
	}
	errorKind(t, git.Discard(ctx, []string{"app/[id]/page.tsx"}, false), core.Conflict)
}
func TestDiscardStagedRenameRestoresBothIndexPaths(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "old.txt", "old\n")
	commitFixture(t, git, "old.txt")
	fixtureGit(t, root, "mv", "old.txt", "new.txt")
	if err := git.Discard(ctx, []string{"new.txt"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "old.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("new path remains")
	}
	if text := fixtureGit(t, root, "status", "--porcelain"); text != "" {
		t.Fatalf("status=%q", text)
	}
}
func TestStashIncludesUntrackedAndApplyUsesImmutableSHA(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "base", "base\n")
	commitFixture(t, git, "base")
	writeFixture(t, root, "first", "first\n")
	if _, err := git.StashSave(ctx); err != nil {
		t.Fatal(err)
	}
	stashes, err := git.StashList(ctx)
	if err != nil || len(stashes) != 1 {
		t.Fatalf("stashes=%+v %v", stashes, err)
	}
	selected := stashes[0].SHA
	writeFixture(t, root, "second", "second\n")
	if _, err := git.StashSave(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := git.StashApply(ctx, selected, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "first")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "second")); !os.IsNotExist(err) {
		t.Fatal("applied wrong renumbered stash")
	}
	if stashes, err = git.StashList(ctx); err != nil || len(stashes) != 2 {
		t.Fatal("apply removed recovery backup")
	}
}
func TestCheckoutAutostashPreservesIndexAndRetainsRecoveryOnSuccessAndFailure(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "file", "base\n")
	commitFixture(t, git, "file")
	fixtureGit(t, root, "branch", "other")
	writeFixture(t, root, "file", "staged\n")
	if err := git.Stage(ctx, []string{"file"}); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "file", "working\n")
	writeFixture(t, root, "untracked", "new\n")
	result, err := git.CheckoutAutostash(ctx, "other", false)
	if err != nil || !result.Stashed || result.PopConflicted {
		t.Fatalf("outcome=%+v %v", result, err)
	}
	if text := fixtureGit(t, root, "show", ":file"); text != "staged" {
		t.Fatalf("index=%q", text)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "file")); string(data) != "working\n" {
		t.Fatal("worktree lost")
	}
	_, err = git.CheckoutAutostash(ctx, "missing", false)
	errorKind(t, err, core.Conflict)
	if text := fixtureGit(t, root, "show", ":file"); text != "staged" {
		t.Fatal("failed switch lost index")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "untracked")); string(data) != "new\n" {
		t.Fatal("failed switch lost untracked")
	}
	stashes, err := git.StashList(ctx)
	if err != nil || len(stashes) < 2 {
		t.Fatalf("recovery backups=%+v %v", stashes, err)
	}
	for _, stash := range stashes {
		if !strings.Contains(stash.Message, "recovery backup") {
			t.Fatalf("stash=%+v", stash)
		}
	}
}
