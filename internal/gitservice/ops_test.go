package gitservice

import (
	"context"
	"otto/internal/core"
	"testing"
)

func TestSequencerConflictsAreNormalOutcomes(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"cherry-pick", "revert"} {
		t.Run(op, func(t *testing.T) {
			g, root := fixture(t)
			ctx := context.Background()
			writeFixture(t, root, "file", "base\n")
			fixtureGit(t, root, "add", ".")
			fixtureGit(t, root, "commit", "-m", "base")
			fixtureGit(t, root, "checkout", "-b", "feature")
			writeFixture(t, root, "file", "feature\n")
			fixtureGit(t, root, "commit", "-am", "feature")
			sha := fixtureGit(t, root, "rev-parse", "HEAD")
			if op == "cherry-pick" {
				fixtureGit(t, root, "checkout", "main")
			}
			writeFixture(t, root, "file", "later\n")
			fixtureGit(t, root, "commit", "-am", "later")
			var err error
			if op == "cherry-pick" {
				err = g.CherryPick(ctx, sha)
			} else {
				err = g.Revert(ctx, sha)
			}
			if err != nil {
				t.Fatalf("normal conflict returned error: %v", err)
			}
			paths, err := g.ConflictedPaths(ctx)
			if err != nil || len(paths) != 1 {
				t.Fatalf("paths=%v err=%v", paths, err)
			}
		})
	}
}
func TestRepoOpsRespectOwnConfigAndRemoteValidation(t *testing.T) {
	t.Parallel()
	g, root := fixture(t)
	ctx := context.Background()
	fixtureGit(t, root, "config", "pull.rebase", "yes")
	fixtureGit(t, root, "config", "branch.main.rebase", "false")
	fixtureGit(t, root, "config", "pull.ff", "only")
	if got := g.PullModeDefault(ctx); got != "ff_only" {
		t.Fatal(got)
	}
	fixtureGit(t, root, "config", "branch.main.rebase", "m")
	if got := g.PullModeDefault(ctx); got != "rebase" {
		t.Fatal(got)
	}
	fixtureGit(t, root, "config", "commit.gpgsign", "yes")
	cfg := g.CommitConfig(ctx)
	if cfg.GPGSign {
		t.Fatal("source only recognizes literal true for signing toggle")
	}
	_, err := g.RemoteOp(ctx, "add", "-bad", nil)
	errorKind(t, err, core.Invalid)
	url := "https://example.invalid/team/repo.git"
	remotes, err := g.RemoteOp(ctx, "add", "origin", &url)
	if err != nil || len(remotes) != 1 {
		t.Fatalf("remotes=%v err=%v", remotes, err)
	}
	remotes, err = g.RemoteOp(ctx, "remove", "origin", nil)
	if err != nil || len(remotes) != 0 {
		t.Fatalf("remotes=%v err=%v", remotes, err)
	}
}
