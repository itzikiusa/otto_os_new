package gitservice

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func workingDiffActualGit(t *testing.T) {
	t.Helper()
	if os.Getenv("OTTO_TEST_WORKING_DIFF_GIT") != "1" {
		t.Skip("root-only private actual Git fixture: set OTTO_TEST_WORKING_DIFF_GIT=1")
	}
}
func TestWorkingDiffSourcePreservesIndexAndIncludesStagedUnstagedAndNew(t *testing.T) {
	workingDiffActualGit(t)
	g, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "tracked.txt", "base\n")
	writeFixture(t, root, ".gitignore", "ignored.txt\n")
	fixtureGit(t, root, "add", ".")
	fixtureGit(t, root, "commit", "-qm", "fixture")
	writeFixture(t, root, "tracked.txt", "staged\n")
	fixtureGit(t, root, "add", "tracked.txt")
	writeFixture(t, root, "tracked.txt", "unstaged newest\n")
	writeFixture(t, root, "new file.txt", "new content\n")
	writeFixture(t, root, "ignored.txt", "must be ignored\n")
	indexPath := filepath.Join(root, ".git", "index")
	index, e := os.ReadFile(indexPath)
	if e != nil {
		t.Fatal(e)
	}
	staged := fixtureGit(t, root, "diff", "--cached")
	diff, cut, e := g.WorkingDiffWithUntrackedCapped(ctx, 200*1024)
	if e != nil {
		t.Fatal(e)
	}
	if cut {
		t.Fatal("complete source preview reported cut")
	}
	if !strings.Contains(diff, "+unstaged newest") {
		t.Fatal(diff)
	}
	if !strings.Contains(diff, "+new content") {
		t.Fatal(diff)
	}
	if strings.Contains(diff, "must be ignored") {
		t.Fatal(diff)
	}
	after, e := os.ReadFile(indexPath)
	if e != nil || !bytes.Equal(after, index) {
		t.Fatal("preview mutated index", e)
	}
	if got := fixtureGit(t, root, "diff", "--cached"); got != staged {
		t.Fatal("preview changed staged patch", got, staged)
	}
	writeFixture(t, root, "big.txt", strings.Repeat("א", 200000))
	diff, cut, e = g.WorkingDiffWithUntrackedCapped(ctx, 1025)
	if e != nil {
		t.Fatal(e)
	}
	if !cut {
		t.Fatal("huge untracked patch not marked cut")
	}
	if len(diff) > 1025 {
		t.Fatal("byte cap exceeded", len(diff))
	}
	after, e = os.ReadFile(indexPath)
	if e != nil || !bytes.Equal(after, index) {
		t.Fatal("capped preview mutated index", e)
	}
	if !utf8.ValidString(diff) {
		t.Fatal("invalid UTF8 display")
	}
}
func TestWorkingDiffSourceUnbornHeadDoesNotStageNewFiles(t *testing.T) {
	workingDiffActualGit(t)
	g, root := fixture(t)
	writeFixture(t, root, "new.txt", "new\n")
	diff, cut, e := g.WorkingDiffWithUntrackedCapped(context.Background(), 4096)
	if e != nil {
		t.Fatal(e)
	}
	if cut {
		t.Fatal("unborn preview cut")
	}
	if !strings.Contains(diff, "+new") {
		t.Fatal(diff)
	}
	if _, e = os.Stat(filepath.Join(root, ".git", "index")); !os.IsNotExist(e) {
		t.Fatal("preview created index", e)
	}
}
func TestWorkingDiffZeroDoesNotProbePathOrRunGit(t *testing.T) {
	g := New(filepath.Join(t.TempDir(), "absent"), Options{GitBinary: filepath.Join(t.TempDir(), "must-not-run")})
	defer g.Close()
	diff, cut, e := g.WorkingDiffWithUntrackedCapped(context.Background(), 0)
	if e != nil || diff != "" || !cut {
		t.Fatal(diff, cut, e)
	}
}
