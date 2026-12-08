package gitservice

import (
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"testing"
)

func mergeFixture(t *testing.T, ours, theirs []byte) (*LocalGit, string) {
	t.Helper()
	git, root := fixture(t)
	writeFixture(t, root, "file", "base\n")
	commitFixture(t, git, "file")
	fixtureGit(t, root, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(root, "file"), theirs, 0600); err != nil {
		t.Fatal(err)
	}
	commitFixture(t, git, "file")
	fixtureGit(t, root, "checkout", "main")
	if err := os.WriteFile(filepath.Join(root, "file"), ours, 0600); err != nil {
		t.Fatal(err)
	}
	commitFixture(t, git, "file")
	return git, root
}
func TestMergeConflictsAreNormalAndResolutionConfinesWrites(t *testing.T) {
	t.Parallel()
	git, root := mergeFixture(t, []byte("ours\n"), []byte("theirs\n"))
	ctx := context.Background()
	preview, err := git.MergePreview(ctx, "feature", "main")
	if err != nil || !preview.Conflicts || len(preview.ConflictedFiles) != 1 {
		t.Fatalf("preview=%+v %v", preview, err)
	}
	result, err := git.Merge(ctx, "feature", "main", "merge_commit", false)
	if err != nil || result.Status != "conflicts" {
		t.Fatalf("merge=%+v %v", result, err)
	}
	file, err := git.ReadConflict(ctx, "file")
	if err != nil || file.IsBinary || len(file.Segments) != 1 || len(file.Segments[0].Base) != 1 {
		t.Fatalf("conflict=%+v %v", file, err)
	}
	for _, path := range []string{"../outside", ".git/config", "/absolute", "missing"} {
		if err := git.WriteResolution(ctx, path, "planted\n"); err == nil {
			t.Fatalf("allowed write %q", path)
		}
	}
	if err := git.WriteResolution(ctx, "file", "resolved\n"); err != nil {
		t.Fatal(err)
	}
	result, err = git.CompleteMerge(ctx, nil)
	if err != nil || result.Status != "merged" || result.Commit == nil {
		t.Fatalf("complete=%+v %v", result, err)
	}
	if text, err := os.ReadFile(filepath.Join(root, "file")); err != nil || string(text) != "resolved\n" {
		t.Fatal("resolution lost")
	}
}
func TestBinaryConflictKeepsExactBytesAndCannotBeRecomposed(t *testing.T) {
	t.Parallel()
	ours, theirs := []byte{0, 1, 2, 3}, []byte{0, 9, 8, 7}
	git, root := mergeFixture(t, ours, theirs)
	ctx := context.Background()
	result, err := git.Merge(ctx, "feature", "main", "merge_commit", false)
	if err != nil || result.Status != "conflicts" {
		t.Fatalf("merge=%+v %v", result, err)
	}
	file, err := git.ReadConflict(ctx, "file")
	if err != nil || !file.IsBinary || len(file.Segments) != 0 {
		t.Fatalf("binary=%+v %v", file, err)
	}
	errorKind(t, git.WriteResolution(ctx, "file", ""), core.Invalid)
	if err := git.ResolveSide(ctx, "file", "theirs"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "file")); string(data) != string(theirs) {
		t.Fatalf("binary changed=%v", data)
	}
}
func TestAbortWithoutOperationPreservesWorkAndSquashAbortPreservesUnrelatedEdits(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "tracked", "base\n")
	writeFixture(t, root, "unrelated", "base\n")
	commitFixture(t, git, "tracked", "unrelated")
	writeFixture(t, root, "unrelated", "keep\n")
	_, err := git.AbortMerge(ctx)
	errorKind(t, err, core.Conflict)
	if data, _ := os.ReadFile(filepath.Join(root, "unrelated")); string(data) != "keep\n" {
		t.Fatal("stale abort deleted work")
	}
	writeFixture(t, root, "unrelated", "base\n")
	fixtureGit(t, root, "checkout", "-b", "feature")
	writeFixture(t, root, "tracked", "new\n")
	commitFixture(t, git, "tracked")
	fixtureGit(t, root, "checkout", "main")
	result, err := git.Merge(ctx, "feature", "main", "squash", false)
	if err != nil || result.Commit != nil {
		t.Fatalf("squash=%+v %v", result, err)
	}
	writeFixture(t, root, "unrelated", "keep\n")
	if _, err := git.AbortMerge(ctx); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "unrelated")); string(data) != "keep\n" {
		t.Fatal("squash abort deleted unrelated edit")
	}
}
func TestMergeIdenticalTipDoesNotCreateEmptyCommit(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "file", "base\n")
	sha := commitFixture(t, git, "file")
	fixtureGit(t, root, "branch", "feature")
	result, err := git.Merge(ctx, "feature", "main", "merge_commit", false)
	if err != nil || result.Status != "up_to_date" || result.Commit != nil {
		t.Fatalf("result=%+v %v", result, err)
	}
	if head := fixtureGit(t, root, "rev-parse", "HEAD"); head != sha {
		t.Fatal("identical merge minted empty commit")
	}
}
