package gitservice

import (
	"context"
	"otto/internal/core"
	"strings"
	"testing"
)

func pushFixture(t *testing.T) (*LocalGit, string) {
	g, root := fixture(t)
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "base")
	fixtureGit(t, root, "remote", "add", "upstream", "https://example.invalid/review.git")
	fixtureGit(t, root, "config", "branch.main.remote", "upstream")
	fixtureGit(t, root, "config", "branch.main.merge", "refs/heads/review")
	fixtureGit(t, root, "config", "push.default", "upstream")
	fixtureGit(t, root, "update-ref", "refs/remotes/upstream/review", "HEAD")
	return g, root
}
func TestForcePushPinsSourceDestinationLeaseWithoutExecuting(t *testing.T) {
	t.Parallel()
	g, root := pushFixture(t)
	ctx := context.Background()
	target, err := g.PushTarget(ctx)
	if err != nil || target.Remote != "upstream" || target.DestinationRef != "refs/heads/review" {
		t.Fatalf("target=%+v err=%v", target, err)
	}
	args, err := g.ForcePushArgs(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, target.SourceSHA+":refs/heads/review") || !strings.Contains(joined, "--force-with-lease=refs/heads/review:"+*target.RemoteSHA) {
		t.Fatal(joined)
	}
	fixtureGit(t, root, "checkout", "-b", "other")
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "other")
	_, err = g.ForcePushArgs(ctx, target)
	errorKind(t, err, core.Conflict)
}
func TestForcePushRejectsUnintegratedRemoteAndAmbiguousConfiguration(t *testing.T) {
	t.Parallel()
	g, root := pushFixture(t)
	ctx := context.Background()
	fixtureGit(t, root, "checkout", "-b", "other")
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "incoming")
	incoming := fixtureGit(t, root, "rev-parse", "HEAD")
	fixtureGit(t, root, "checkout", "main")
	fixtureGit(t, root, "update-ref", "refs/remotes/upstream/review", incoming)
	target, err := g.PushTarget(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.ForcePushArgs(ctx, target)
	errorKind(t, err, core.Conflict)
	fixtureGit(t, root, "config", "url.https://other.invalid/.insteadOf", "https://example.invalid/")
	_, err = g.PushTarget(ctx)
	errorKind(t, err, core.Conflict)
}
func TestNormalPushToPrivateBareOriginTracksExplicitBranch(t *testing.T) {
	t.Parallel()
	g, root := fixture(t)
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "base")
	bare := t.TempDir()
	fixtureGit(t, bare, "init", "--bare")
	fixtureGit(t, root, "remote", "add", "origin", bare)
	branch := "main"
	if _, err := g.PushWith(context.Background(), &branch, false, nil); err != nil {
		t.Fatal(err)
	}
	if got := fixtureGit(t, root, "rev-parse", "--abbrev-ref", "main@{upstream}"); got != "origin/main" {
		t.Fatal(got)
	}
	if got := fixtureGit(t, bare, "rev-parse", "refs/heads/main"); got != fixtureGit(t, root, "rev-parse", "HEAD") {
		t.Fatal("wrong remote commit")
	}
}
