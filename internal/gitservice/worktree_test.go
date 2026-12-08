package gitservice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorktreeReuseAndReattachPreserveBranchCommits(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "base", "base\n")
	commitFixture(t, git, "base")
	path := filepath.Join(t.TempDir(), "tree")
	created, err := git.WorktreeAddIfAbsent(ctx, path, "agent", "main")
	if err != nil || !created {
		t.Fatalf("created=%v %v", created, err)
	}
	writeFixture(t, path, "work", "work\n")
	fixtureGit(t, path, "add", "work")
	fixtureGit(t, path, "commit", "-m", "work")
	head := fixtureGit(t, path, "rev-parse", "HEAD")
	created, err = git.WorktreeAddIfAbsent(ctx, path, "agent", "main")
	if err != nil || created {
		t.Fatalf("reuse=%v %v", created, err)
	}
	if current := fixtureGit(t, path, "rev-parse", "HEAD"); current != head {
		t.Fatal("reuse reset committed work")
	}
	if err := git.WorktreeRemoveChecked(ctx, path, false); err != nil {
		t.Fatal(err)
	}
	created, err = git.WorktreeAddIfAbsent(ctx, path, "agent", "main")
	if err != nil || !created {
		t.Fatalf("reattach=%v %v", created, err)
	}
	if current := fixtureGit(t, path, "rev-parse", "HEAD"); current != head {
		t.Fatal("reattach reset committed work")
	}
}
func TestWorktreeListDistinguishesDirtyKnownAndForgedPointers(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "base", "base\n")
	commitFixture(t, git, "base")
	path := filepath.Join(t.TempDir(), "tree")
	if _, err := git.WorktreeAddIfAbsent(ctx, path, "agent", "main"); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, path, "new", "dirty\n")
	rows, err := git.Worktrees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !rows[0].IsMain || !rows[0].DirtyKnown || !rows[1].DirtyKnown || !rows[1].Dirty {
		t.Fatalf("rows=%+v", rows)
	}
	common := filepath.Join(root, ".git")
	if !WorktreeRoundTrips(path, common) {
		t.Fatal("legitimate pointer rejected")
	}
	dotGit := filepath.Join(path, ".git")
	data, err := os.ReadFile(dotGit)
	if err != nil {
		t.Fatal(err)
	}
	admin := strings.TrimSpace(strings.TrimPrefix(string(data), "gitdir:"))
	if err := os.WriteFile(filepath.Join(admin, "gitdir"), []byte(filepath.Join(t.TempDir(), "forged.git")), 0600); err != nil {
		t.Fatal(err)
	}
	if WorktreeRoundTrips(path, common) {
		t.Fatal("forged backlink accepted")
	}
}
func TestWorktreeUnknownProbeCannotAuthorizeForcedRemoval(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "base", "base\n")
	commitFixture(t, git, "base")
	path := filepath.Join(t.TempDir(), "tree")
	if _, err := git.WorktreeAddIfAbsent(ctx, path, "agent", "main"); err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(t.TempDir(), "git-fixture")
	body := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = status ]; then exit 1; fi\nexec %q \"$@\"\n", realGit)
	if err := os.WriteFile(shim, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	unknown := New(root, Options{GitBinary: shim, Environment: git.options.Environment, WorktreeProbeTimeout: 100 * time.Millisecond})
	defer unknown.Close()
	rows, err := unknown.Worktrees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.DirtyKnown {
			t.Fatal("failed probe reported known clean")
		}
	}
}
