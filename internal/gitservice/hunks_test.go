package gitservice

import (
	"bytes"
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"testing"
)

func hunkRequest(t *testing.T, git *LocalGit, path, operation string) StageHunkRequest {
	t.Helper()
	kind := "worktree"
	if operation == "unstage" {
		kind = "staged"
	}
	result, err := git.Diff(context.Background(), DiffTarget{Kind: kind}, DiffOptions{Path: ptr(path)})
	if err != nil || len(result.Files) != 1 || len(result.Files[0].Hunks) == 0 {
		t.Fatalf("diff=%+v %v", result, err)
	}
	return StageHunkRequest{Path: path, HunkIndex: 0, HunkHeader: result.Files[0].Hunks[0].Header, Fingerprint: result.Files[0].Fingerprint, Op: operation}
}
func TestHunkStagePreservesRawBytesAndRejectsSameCoordinateContentChange(t *testing.T) {
	t.Parallel()
	for _, sample := range []struct {
		name     string
		old, new []byte
	}{{"crlf", []byte("old\r\ncontext\r\n"), []byte("new\r\ncontext\r\n")}, {"no-newline", []byte("old"), []byte("new")}, {"latin1", []byte{'o', 'l', 'd', '\n'}, []byte{'c', 'a', 'f', 0xe9, '\n'}}} {
		t.Run(sample.name, func(t *testing.T) {
			git, root := fixture(t)
			ctx := context.Background()
			if err := os.WriteFile(filepath.Join(root, "file"), sample.old, 0600); err != nil {
				t.Fatal(err)
			}
			commitFixture(t, git, "file")
			if err := os.WriteFile(filepath.Join(root, "file"), sample.new, 0600); err != nil {
				t.Fatal(err)
			}
			request := hunkRequest(t, git, "file", "stage")
			if _, err := git.HunkOperation(ctx, request); err != nil {
				t.Fatal(err)
			}
			out, err := git.raw(ctx, []string{"show", ":file"}, nil, nil, localRead)
			if err != nil || out.code != 0 || !bytes.Equal(out.stdout, sample.new) {
				t.Fatalf("index=%q expected=%q err=%v", out.stdout, sample.new, err)
			}
		})
	}
	git, root := fixture(t)
	writeFixture(t, root, "file", "old\n")
	commitFixture(t, git, "file")
	writeFixture(t, root, "file", "new\n")
	request := hunkRequest(t, git, "file", "stage")
	writeFixture(t, root, "file", "different\n")
	_, err := git.HunkOperation(context.Background(), request)
	errorKind(t, err, core.Conflict)
	if text := fixtureGit(t, root, "diff", "--cached", "--name-only"); text != "" {
		t.Fatal("stale fingerprint changed index")
	}
}
func TestPartialUnstageAndDiscardKeepUnselectedChangesAndBackup(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "file", "one\ntwo\nthree\n")
	commitFixture(t, git, "file")
	writeFixture(t, root, "file", "ONE\nTWO\nthree\n")
	if err := git.Stage(ctx, []string{"file"}); err != nil {
		t.Fatal(err)
	}
	request := hunkRequest(t, git, "file", "unstage")
	request.Lines = &[]int{0, 2}
	if _, err := git.HunkOperation(ctx, request); err != nil {
		t.Fatal(err)
	}
	if text := fixtureGit(t, root, "show", ":file"); text != "one\nTWO\nthree" {
		t.Fatalf("index=%q", text)
	}
	request = hunkRequest(t, git, "file", "discard")
	request.Confirm = true
	result, err := git.HunkOperation(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if result.BackupStash == nil {
		t.Fatal("discard omitted backup")
	}
	if text, err := os.ReadFile(filepath.Join(root, "file")); err != nil || string(text) != "one\nTWO\nthree\n" {
		t.Fatalf("worktree=%q err=%v", text, err)
	}
	list, err := git.StashList(ctx)
	if err != nil || len(list) == 0 || list[0].SHA != *result.BackupStash {
		t.Fatalf("backup=%+v %v", list, err)
	}
}
func TestHunkDiscardRequiresConfirmationBeforeBackup(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	writeFixture(t, root, "file", "old\n")
	commitFixture(t, git, "file")
	writeFixture(t, root, "file", "new\n")
	request := hunkRequest(t, git, "file", "discard")
	_, err := git.HunkOperation(context.Background(), request)
	errorKind(t, err, core.Invalid)
	if list, err := git.StashList(context.Background()); err != nil || len(list) != 0 {
		t.Fatal("invalid request created backup")
	}
}
func TestTypechangeMergedHunkIndicesDoNotWrapPastLastBlock(t *testing.T) {
	raw := []byte("diff --git a/link b/link\ndeleted file mode 120000\nindex 1111111..0000000\n--- a/link\n+++ /dev/null\n@@ -1 +0,0 @@\n-old\n\\ No newline at end of file\ndiff --git a/link b/link\nnew file mode 100644\nindex 0000000..2222222\n--- /dev/null\n+++ b/link\n@@ -0,0 +1 @@\n+new\n")
	if patch, err := BuildHunkPatch(raw, "link", 1, "@@ -0,0 +1 @@", nil, false); err != nil || !bytes.Contains(patch, []byte("+new")) {
		t.Fatalf("second hunk=%q %v", patch, err)
	}
	_, err := BuildHunkPatch(raw, "link", 2, "@@ -0,0 +1 @@", nil, false)
	errorKind(t, err, core.Conflict)
}
