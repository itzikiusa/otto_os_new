package gitservice

import (
	"context"
	"fmt"
	"otto/internal/core"
	"testing"
)

func TestInteractivePlanGuardsAndSubjectsCannotBecomeCommands(t *testing.T) {
	t.Parallel()
	g, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "base", "base\n")
	fixtureGit(t, root, "add", ".")
	fixtureGit(t, root, "commit", "-m", "base")
	fixtureGit(t, root, "branch", "onto")
	for i := 0; i < 2; i++ {
		writeFixture(t, root, fmt.Sprint(i), "value\n")
		fixtureGit(t, root, "add", ".")
		fixtureGit(t, root, "commit", "-m", fmt.Sprint("commit", i))
	}
	plan, err := g.InteractivePlan(ctx, "onto")
	if err != nil || len(plan.Commits) != 2 {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	bad := plan
	bad.HeadSHA = "stale"
	_, err = g.StartInteractiveRebase(ctx, bad)
	errorKind(t, err, core.Conflict)
	bad = plan
	bad.Commits = append([]PlanCommit{}, plan.Commits...)
	bad.Commits[1] = bad.Commits[0]
	_, err = g.StartInteractiveRebase(ctx, bad)
	errorKind(t, err, core.Invalid)
	plan.Commits[0].Subject = "exec touch forbidden"
	plan.Commits[1].Action = "squash"
	status, err := g.StartInteractiveRebase(ctx, plan)
	if err != nil || len(status.Changes) != 0 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	if got := fixtureGit(t, root, "rev-list", "--count", "onto..HEAD"); got != "1" {
		t.Fatal(got)
	}
	log, err := g.RecoveryLog(ctx, 500, 0)
	if err != nil || len(log) == 0 || log[0].SHA == "" {
		t.Fatalf("log=%+v err=%v", log, err)
	}
}
func TestBisectRequiresFreshCandidateAndPreservesDirtyWork(t *testing.T) {
	t.Parallel()
	g, root := fixture(t)
	ctx := context.Background()
	var commits []string
	for i := 0; i < 6; i++ {
		writeFixture(t, root, "file", fmt.Sprint(i))
		fixtureGit(t, root, "add", ".")
		fixtureGit(t, root, "commit", "-m", fmt.Sprint(i))
		commits = append(commits, fixtureGit(t, root, "rev-parse", "HEAD"))
	}
	state, err := g.BisectAction(ctx, BisectRequest{Op: "start", Good: &commits[0], Bad: &commits[5]})
	if err != nil || !state.Active {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	stale := "stale"
	_, err = g.BisectAction(ctx, BisectRequest{Op: "good", ExpectedHead: &stale})
	errorKind(t, err, core.Conflict)
	writeFixture(t, root, "file", "keep test work")
	_, err = g.BisectAction(ctx, BisectRequest{Op: "reset"})
	errorKind(t, err, core.Conflict)
	fixtureGit(t, root, "restore", "file")
	state, err = g.BisectAction(ctx, BisectRequest{Op: "bad", ExpectedHead: &state.CurrentSHA})
	if err != nil {
		t.Fatal(err)
	}
	state, err = g.BisectAction(ctx, BisectRequest{Op: "reset"})
	if err != nil || state.Active || state.CurrentSHA != commits[5] {
		t.Fatalf("state=%+v err=%v", state, err)
	}
}
func TestUnbornBisectStateIsInactive(t *testing.T) {
	t.Parallel()
	g, _ := fixture(t)
	state, err := g.BisectState(context.Background())
	if err != nil || state.Active || state.CurrentSHA != "" {
		t.Fatalf("state=%+v err=%v", state, err)
	}
}
