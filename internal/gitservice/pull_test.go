package gitservice

import (
	"context"
	"os"
	"testing"
)

func TestPullPrivateBareConflictIsNormalAndAutostashKeepsRecovery(t *testing.T) {
	t.Parallel()
	g, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "file", "base\n")
	fixtureGit(t, root, "add", ".")
	fixtureGit(t, root, "commit", "-m", "base")
	bare := t.TempDir()
	fixtureGit(t, bare, "init", "--bare")
	fixtureGit(t, root, "remote", "add", "origin", bare)
	fixtureGit(t, root, "push", "-u", "origin", "main")
	other := t.TempDir()
	fixtureGit(t, other, "init", "-b", "main")
	fixtureGit(t, other, "config", "user.name", "Fixture")
	fixtureGit(t, other, "config", "user.email", "fixture@example.invalid")
	fixtureGit(t, other, "remote", "add", "origin", bare)
	fixtureGit(t, other, "pull", "origin", "main")
	writeFixture(t, other, "file", "incoming\n")
	fixtureGit(t, other, "commit", "-am", "incoming")
	fixtureGit(t, other, "push", "origin", "main")
	writeFixture(t, root, "file", "local\n")
	fixtureGit(t, root, "commit", "-am", "local")
	writeFixture(t, root, "unsaved", "retain me")
	out, note, err := g.PullAutostashMode(ctx, "merge", nil)
	if err != nil || len(out.ConflictedFiles) != 1 || note == nil {
		t.Fatalf("out=%+v note=%v err=%v", out, note, err)
	}
	if _, err = os.Stat(root + "/unsaved"); !os.IsNotExist(err) {
		t.Fatalf("untracked should stay in recovery stash: %v", err)
	}
	list, err := g.StashList(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("stash=%+v err=%v", list, err)
	}
}
