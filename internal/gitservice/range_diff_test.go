package gitservice

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"testing"
)

func TestRangeDiffRejectsOptionRefsBeforeAnyGitCommand(t *testing.T) {
	g := New(t.TempDir(), Options{GitBinary: filepath.Join(t.TempDir(), "must-not-run")})
	defer g.Close()
	for _, refs := range [][2]string{{"--output=never", "main"}, {"main", "--output=never"}} {
		_, _, e := g.RangeDiffTextCapped(context.Background(), refs[0], refs[1], 128)
		var problem core.Error
		if !errors.As(e, &problem) || problem.Kind != core.Invalid {
			t.Fatal("ref reached command construction", refs, e)
		}
	}
}
func TestRangeDiffSourceNamedHeadExcludesCheckoutAndDirtyWorktree(t *testing.T) {
	if os.Getenv("OTTO_WORKFLOW_GIT_NATIVE") != "1" {
		t.Skip("coordinator-only disposable real Git fixture")
	}
	g, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "a.txt", "one\n")
	fixtureGit(t, root, "add", ".")
	fixtureGit(t, root, "commit", "-m", "init")
	fixtureGit(t, root, "checkout", "-b", "feature-x")
	writeFixture(t, root, "feature.txt", "feature work\n")
	fixtureGit(t, root, "add", ".")
	fixtureGit(t, root, "commit", "-m", "feature")
	fixtureGit(t, root, "checkout", "main")
	fixtureGit(t, root, "checkout", "-b", "develop")
	writeFixture(t, root, "develop.txt", "develop work\n")
	fixtureGit(t, root, "add", ".")
	fixtureGit(t, root, "commit", "-m", "develop")
	writeFixture(t, root, "a.txt", "dirty\n")
	diff, cut, e := g.RangeDiffTextCapped(ctx, "main", "feature-x", 1<<20)
	if e != nil || cut || !strings.Contains(diff, "feature.txt") || strings.Contains(diff, "develop.txt") || strings.Contains(diff, "dirty") {
		t.Fatal(diff, cut, e)
	}
	_, _, e = g.RangeDiffTextCapped(ctx, "main", "nope", 1<<20)
	var problem core.Error
	if !errors.As(e, &problem) || problem.Kind != core.Invalid {
		t.Fatal(e)
	}
	if _, _, e := g.RangeDiffTextCapped(ctx, "main", "--output=/tmp/never-written", 1<<20); e == nil {
		t.Fatal("option accepted")
	}
	if text, cut, e := g.RangeDiffTextCapped(ctx, "main", "feature-x", 16); e != nil || !cut || len(text) > 16 {
		t.Fatal(text, cut, e)
	}
}
