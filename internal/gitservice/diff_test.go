package gitservice

import (
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"testing"
)

func commitFixture(t *testing.T, git *LocalGit, paths ...string) string {
	t.Helper()
	if err := git.Stage(context.Background(), paths); err != nil {
		t.Fatal(err)
	}
	sha, err := git.Commit(context.Background(), "fixture", false)
	if err != nil {
		t.Fatal(err)
	}
	return sha
}
func TestWorkingDiffIncludesTrackedStagedUntrackedAndBinary(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "tracked.txt", "old\n")
	commitFixture(t, git, "tracked.txt")
	writeFixture(t, root, "tracked.txt", "changed\n")
	writeFixture(t, root, "staged.txt", "stage\n")
	writeFixture(t, root, "café.txt", "untracked\n")
	writeFixture(t, root, "binary.bin", "\x00binary\x00")
	if err := git.Stage(ctx, []string{"staged.txt"}); err != nil {
		t.Fatal(err)
	}
	result, err := git.Diff(ctx, DiffTarget{Kind: "working"}, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 4 {
		t.Fatalf("files=%+v", result.Files)
	}
	paths := map[string]FileDiff{}
	for _, file := range result.Files {
		paths[file.Path] = file
		if len(file.Fingerprint) != 64 {
			t.Fatalf("fingerprint=%q", file.Fingerprint)
		}
	}
	if paths["binary.bin"].Added != nil || !paths["binary.bin"].IsBinary {
		t.Fatalf("binary=%+v", paths["binary.bin"])
	}
	if *result.TotalAdded != 3 || *result.TotalDeleted != 1 {
		t.Fatalf("counts=%+v", result)
	}
	summary, err := git.Diff(ctx, DiffTarget{Kind: "working"}, DiffOptions{Summary: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.Files) != 4 || *summary.TotalAdded != 3 || *summary.TotalDeleted != 1 {
		t.Fatalf("summary=%+v", summary)
	}
	for _, file := range summary.Files {
		if len(file.Hunks) != 0 || file.HunksOmitted == nil || !*file.HunksOmitted {
			t.Fatalf("summary patch=%+v", file)
		}
	}
}
func TestThreeDotDiffUsesMergeBaseAndLiteralPerFile(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "root", "base\n")
	commitFixture(t, git, "root")
	if err := git.Checkout(ctx, "feature", true); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "feature", "feature\n")
	commitFixture(t, git, "feature")
	if err := git.Checkout(ctx, "main", false); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "main", "main\n")
	commitFixture(t, git, "main")
	target, err := ParseDiffTarget("range:main...feature")
	if err != nil {
		t.Fatal(err)
	}
	result, err := git.Diff(ctx, target, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 1 || result.Files[0].Path != "feature" {
		t.Fatalf("three-dot=%+v", result.Files)
	}
	writeFixture(t, root, "app/[id]/page.tsx", "literal\n")
	writeFixture(t, root, "app/d/page.tsx", "other\n")
	result, err = git.Diff(ctx, DiffTarget{Kind: "working"}, DiffOptions{Path: ptr("app/[id]/page.tsx")})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 1 || result.Files[0].Path != "app/[id]/page.tsx" {
		t.Fatalf("literal=%+v", result.Files)
	}
}
func TestDiffCapsPreserveCountsFingerprintAndFollowingSmallFile(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "a-large.txt", strings.Repeat("large\n", 50))
	writeFixture(t, root, "z-small.txt", "small\n")
	caps := DiffCaps{FileLines: 5, FileBytes: 100, TotalLines: 20, TotalBytes: 1000}
	result, err := git.Diff(ctx, DiffTarget{Kind: "working"}, DiffOptions{Caps: &caps})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 2 {
		t.Fatalf("files=%+v", result.Files)
	}
	large, small := result.Files[0], result.Files[1]
	if large.TooLarge == nil || !*large.TooLarge || len(large.Hunks) != 0 || *large.Added != 50 || len(large.Fingerprint) != 64 {
		t.Fatalf("large=%+v", large)
	}
	if len(small.Hunks) == 0 || *small.Added != 1 {
		t.Fatalf("small=%+v", small)
	}
}
func TestRefsCommitIDsAnnotatedTagsAndMergedIntegration(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "root", "base\n")
	sha := commitFixture(t, git, "root")
	fixtureGit(t, root, "branch", "landed")
	fixtureGit(t, root, "branch", "develop")
	fixtureGit(t, root, "tag", "-a", "v1", "-m", "annotated")
	refs, err := git.Refs(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs.Tags) != 1 || refs.Tags[0].SHA != sha {
		t.Fatalf("tags=%+v", refs.Tags)
	}
	found := false
	for _, branch := range refs.Local {
		if branch.SHA != sha {
			t.Fatalf("sha=%q", branch.SHA)
		}
		if branch.Name == "main" && branch.MergedIntoBase {
			t.Fatal("base marked disposable")
		}
		if branch.Name == "landed" {
			found = true
			if !branch.MergedIntoBase || len(branch.MergedInto) != 2 {
				t.Fatalf("landed=%+v", branch)
			}
		}
	}
	if !found {
		t.Fatal("missing landed branch")
	}
}

func TestDiffOldPathAloneScopesTrackedAndUntrackedFiles(t *testing.T) {
	t.Parallel()
	g, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "a", "old\n")
	writeFixture(t, root, "b", "old\n")
	commitFixture(t, g, "a", "b")
	writeFixture(t, root, "a", "new\n")
	writeFixture(t, root, "b", "new\n")
	result, err := g.Diff(ctx, DiffTarget{Kind: "worktree"}, DiffOptions{OldPath: ptr("a")})
	if err != nil || len(result.Files) != 1 || result.Files[0].Path != "a" {
		t.Fatalf("tracked=%+v err=%v", result.Files, err)
	}
	writeFixture(t, root, "new-a", "new\n")
	writeFixture(t, root, "new-b", "new\n")
	result, err = g.Diff(ctx, DiffTarget{Kind: "working"}, DiffOptions{OldPath: ptr("new-a")})
	if err != nil || len(result.Files) != 1 || result.Files[0].Path != "new-a" {
		t.Fatalf("untracked=%+v err=%v", result.Files, err)
	}
}
func TestUntrackedSummaryDoesNotReadSymlinkTargetAndScansFullBinaryPrefix(t *testing.T) {
	t.Parallel()
	g, root := fixture(t)
	outside := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(outside, []byte("\x00private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	row, err := g.untrackedSummary("link")
	if err != nil || row.IsBinary || row.Added == nil || *row.Added != 1 {
		t.Fatalf("link=%+v err=%v", row, err)
	}
	writeFixture(t, root, "binary", strings.Repeat("a", 6000)+"\x00")
	row, err = g.untrackedSummary("binary")
	if err != nil || !row.IsBinary || row.Added != nil {
		t.Fatalf("binary=%+v err=%v", row, err)
	}
}
func TestUncappedWorkingDiffFailsReadCeilingInsteadOfReturningTooLarge(t *testing.T) {
	t.Parallel()
	_, root := fixture(t)
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "base")
	writeFixture(t, root, "huge", strings.Repeat("line\n", 500))
	g := New(root, Options{StdoutLimit: 128, Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}})
	defer g.Close()
	_, err := g.Diff(context.Background(), DiffTarget{Kind: "working"}, DiffOptions{})
	errorKind(t, err, core.Upstream)
}

func TestDiffHeadersPreserveInnerBSlashAndQuotedBinaryPaths(t *testing.T) {
	for _, test := range []struct{ raw, path string }{{"diff --git a/Plan b/run.sh b/Plan b/run.sh\nold mode 100644\nnew mode 100755\n", "Plan b/run.sh"}, {"diff --git \"a/file\\tname\" \"b/file\\tname\"\nBinary files differ\n", "file\tname"}} {
		result := ParseDiff([]byte(test.raw), nil)
		if len(result.Files) != 1 || result.Files[0].Path != test.path || result.Files[0].OldPath != nil {
			t.Fatalf("rows=%+v want=%q", result.Files, test.path)
		}
	}
	if got := unquoteGit(`"a/\q\377"`); got != "a/q�" {
		t.Fatalf("unquote=%q", got)
	}
}
