//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"errors"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/runwithottorepo"
	"otto/internal/usage/budget"
	"testing"
	"time"
)

// This fixture starts after the actual Git preparation boundary. It proves the
// concrete SQLite association/start phases, not Git execution. Root separately
// executes the tagged real-Git LaunchBranchReview fixture.
func branchPostGitFixture(t *testing.T, diff string) (*Runtime, *PreparedBranchReview, *runwithottorepo.Repository, string, *budget.Service) {
	t.Helper()
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	repo, x := r.o.GitStore.GetRepo(ctx, q.RepoID)
	must(t, x)
	ws, x := r.o.Workspaces.Get(ctx, q.WorkspaceID)
	must(t, x)
	users, x := r.o.Users.List(ctx)
	must(t, x)
	runs := runwithottorepo.NewRepository(r.o.Reviews.store)
	run, x := runs.Create(ctx, runwithottorepo.NewRun{WorkspaceID: ws.ID, SourceKind: runwithottorepo.SourceFinding, SourceRef: "owned", Mode: runwithottorepo.SingleAgent, OriginKind: runwithottorepo.OriginUI, CreatedBy: users[0].ID, RepoID: &repo.ID})
	must(t, x)
	budgets, x := budget.New(r.o.Reviews.store, unreadReviewTotals{t})
	must(t, x)
	request := BranchReviewRequest{RepoID: repo.ID, WorktreePath: repo.Path, Base: ptr("recorded-head"), ConfigOverride: q.ConfigOverride, JiraContext: ptr("ticket"), RunContext: ptr("prior context"), ForRun: &run.ID}
	prepared := r.preparedBranch(request, repo, ws, gitservice.ResolvedBase{DiffRef: "recorded-head", Branch: "resolved-target"}, diff, "recorded-head")
	return r, prepared, runs, run.ID, budgets
}
func TestSourceBranchLaunchPersistsConcreteRunAssociationBeforeDone(t *testing.T) {
	r, p, runs, runID, budgets := branchPostGitFixture(t, " \n")
	ctx := context.Background()
	sub := r.o.Events.Subscribe()
	defer sub.Close()
	row, x := p.Create(ctx, budgets)
	must(t, x)
	if _, x = sub.TryRecv(); !errors.Is(x, events.ErrEmpty) {
		t.Fatal("Create announced before durable association", x)
	}
	must(t, p.associateRun(ctx, runs))
	got, x := runs.Get(ctx, runID)
	must(t, x)
	if got.ReviewID == nil || *got.ReviewID != row.ID {
		t.Fatal(got)
	}
	launch, x := p.Start(ctx)
	must(t, x)
	if launch.ReviewID != row.ID || !launch.NoChanges || launch.DiffBytes != 2 || launch.Resolved.Branch != "resolved-target" {
		t.Fatal(launch)
	}
	select {
	case <-launch.Done:
	default:
		t.Fatal("empty diff launched background work")
	}
	notice, x := sub.TryRecv()
	must(t, x)
	changed, ok := notice.(events.ReviewChanged)
	if !ok || changed.ReviewID != row.ID || changed.Status != "done" {
		t.Fatal(notice)
	}
	stored, x := r.o.Reviews.GetReview(ctx, row.ID)
	must(t, x)
	if stored.Status != ReviewDone || len(stored.Agents) != 0 {
		t.Fatal(stored)
	}
}
func TestSourceBranchAssociationFailureNeverDispatchesAndPreservesSourceRow(t *testing.T) {
	r, p, runs, runID, budgets := branchPostGitFixture(t, "changed\n")
	ctx := context.Background()
	sub := r.o.Events.Subscribe()
	defer sub.Close()
	row, x := p.Create(ctx, budgets)
	must(t, x)
	_, x = r.o.Reviews.store.Writer.ExecContext(ctx, `CREATE TRIGGER reject_branch_review_link BEFORE UPDATE OF review_id ON otto_runs BEGIN SELECT RAISE(ABORT,'owned association failure'); END`)
	must(t, x)
	if x = p.associateRun(ctx, runs); x == nil {
		t.Fatal("actual failed association accepted")
	}
	got, x := runs.Get(ctx, runID)
	must(t, x)
	if got.ReviewID != nil {
		t.Fatal(got)
	}
	stored, x := r.o.Reviews.GetReview(ctx, row.ID)
	must(t, x)
	if stored.Status != ReviewRunning || len(stored.Agents) != 0 || r.o.Manager.LiveCount() != 0 {
		t.Fatal("failed source for_run association spawned work or changed its row", stored)
	}
	if _, x = sub.TryRecv(); !errors.Is(x, events.ErrEmpty) {
		t.Fatal("association failure announced/spawned", x)
	}
}
func TestSourceBranchPreparedCopiesInputsAndOwnsAcceptedAttempt(t *testing.T) {
	r, p, runs, runID, budgets := branchPostGitFixture(t, "changed\n")
	ctx := context.Background()
	snapshot := p.Snapshot()
	snapshot.Request.ConfigOverride.Agents[0].Skill = "mutated"
	*snapshot.Request.JiraContext = "mutated"
	again := p.Snapshot()
	if again.Request.ConfigOverride.Agents[0].Skill == "mutated" || *again.Request.JiraContext != "ticket" {
		t.Fatal("prepared source Rust clones are aliased")
	}
	held, x := r.o.Pool.Acquire(ctx)
	must(t, x)
	defer held()
	row, x := p.Create(ctx, budgets)
	must(t, x)
	must(t, p.associateRun(ctx, runs))
	seen := make(chan struct{}, 1)
	r.beforePrompt = func(uint64) {
		got, x := runs.Get(ctx, runID)
		if x != nil || got.ReviewID == nil || *got.ReviewID != row.ID {
			t.Errorf("prompt preceded durable association: %v %v", got, x)
		}
		select {
		case seen <- struct{}{}:
		default:
		}
	}
	caller, cancel := context.WithCancel(ctx)
	launch, x := p.Start(caller)
	must(t, x)
	cancel()
	select {
	case <-seen:
	case <-time.After(time.Second):
		t.Fatal("accepted actual runtime attempt was dropped with caller")
	}
	must(t, r.Cancel(ctx, row.ID))
	select {
	case <-launch.Done:
	case <-time.After(time.Second):
		t.Fatal("canceled actual attempt did not join")
	}
	if _, x = p.Start(ctx); x == nil {
		t.Fatal("prepared launch dispatched twice")
	}
}
func TestSourceOnlyCompleteOrRunningBranchReviewsAdoptable(t *testing.T) {
	cases := []struct {
		status   ReviewStatus
		agents   []string
		fallback bool
		want     bool
	}{
		{ReviewDone, []string{"done", "done"}, false, true}, {ReviewDone, []string{"error", "done"}, false, false}, {ReviewRunning, []string{"running", "pending"}, false, true}, {ReviewError, []string{"done", "done"}, false, false}, {ReviewDone, []string{"done", "done"}, true, false},
	}
	for _, c := range cases {
		row := Review{Status: c.status, SummaryFallback: &c.fallback}
		for _, status := range c.agents {
			row.Agents = append(row.Agents, stateAgent("source", status))
		}
		if got := ReviewAdoptable(row); got != c.want {
			t.Fatal(row, got)
		}
	}
}

func TestBranchWaitJoinsRetiredAttemptCleanup(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	a, release := r.registerAttempt(context.Background(), q.ReviewID)
	entered, finish := make(chan struct{}), make(chan struct{})
	a.afterRelease = func() { close(entered); <-finish }
	done := make(chan struct{})
	go func() { defer close(done); release() }()
	<-entered
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	x := r.WaitForReview(short, q.ReviewID)
	close(finish)
	<-done
	if !errors.Is(x, context.DeadlineExceeded) {
		t.Fatal("review join returned while attempt cleanup remained owned", x)
	}
	must(t, r.WaitForReview(context.Background(), q.ReviewID))
}
