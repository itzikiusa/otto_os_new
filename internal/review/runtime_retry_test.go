//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"os"
	"otto/internal/auth"
	"otto/internal/usage/budget"
	"strings"
	"testing"
)

func reviewRetrySetup(t *testing.T) (*Runtime, RunReviewRequest, auth.Context, *budget.Service) {
	t.Helper()
	r, q, _ := newReviewRuntimeFixture(t)
	users, e := r.o.Users.List(context.Background())
	must(t, e)
	b, e := budget.New(r.o.Reviews.store, unreadReviewTotals{t})
	must(t, e)
	must(t, r.o.Reviews.SetAgents(context.Background(), q.ReviewID, []AgentState{stateAgent("reviewer", "done"), stateAgent("summary", "done")}))
	must(t, r.o.Reviews.SetStatus(context.Background(), q.ReviewID, ReviewDone, nil))
	return r, q, auth.Context{RealUser: users[0], EffectiveUser: users[0]}, b
}
func TestRuntimeRetryAgentRequiresDurablePromptThenRestoresClaimOnMissingDiff(t *testing.T) {
	r, q, a, b := reviewRetrySetup(t)
	ctx := context.Background()
	_, e := r.RetryAgent(ctx, a, q.ReviewID, 0, b, reviewPRServices(t, r))
	if e == nil || !strings.Contains(e.Error(), "prompt is no longer available") {
		t.Fatal(e)
	}
	must(t, r.o.Reviews.SetAgentPrompt(ctx, q.ReviewID, 0, "persisted source prompt"))
	_, e = r.RetryAgent(ctx, a, q.ReviewID, 0, b, reviewPRServices(t, r))
	if e == nil || !strings.Contains(e.Error(), "no stored diff") {
		t.Fatal(e)
	}
	row, e := r.o.Reviews.GetReview(ctx, q.ReviewID)
	must(t, e)
	if row.Agents[0].Status != "done" {
		t.Fatal("failed staging stranded claim", row.Agents[0])
	}
	if r.o.Manager.LiveCount() != 0 {
		t.Fatal("failed retry spawned session")
	}
}
func TestRuntimeQueuedReviewerRetryIsExclusiveCancelableAndJoined(t *testing.T) {
	r, q, a, b := reviewRetrySetup(t)
	ctx := context.Background()
	release, e := r.o.Pool.Acquire(ctx)
	must(t, e)
	defer release()
	must(t, r.o.Reviews.SetAgentPrompt(ctx, q.ReviewID, 0, "persisted source prompt"))
	must(t, r.o.Reviews.SetDiff(ctx, q.ReviewID, "original diff"))
	_, e = r.RetryAgent(ctx, a, q.ReviewID, 0, b, reviewPRServices(t, r))
	must(t, e)
	if !r.agentRegistered(q.ReviewID, 0) {
		t.Fatal("queued retry has no stop flag")
	}
	if _, e = r.RetryAgent(ctx, a, q.ReviewID, 0, b, reviewPRServices(t, r)); e == nil {
		t.Fatal("duplicate retry accepted")
	}
	if _, e = r.StopAgent(ctx, q.ReviewID, 0); e == nil {
		t.Fatal("live queued pending row may not be stopped")
	}
	must(t, r.Close(ctx))
	row, e := r.o.Reviews.GetReview(ctx, q.ReviewID)
	must(t, e)
	if row.Agents[0].Status != "error" || r.o.Manager.LiveCount() != 0 {
		t.Fatal(row.Agents)
	}
	if _, e = os.Stat(PromptPathIn(r.o.TempDir, q.ReviewID, 0)); !os.IsNotExist(e) {
		t.Fatal("last retry did not sweep temporary files", e)
	}
}
func TestRuntimeSummarizerRetryRefusesEmptyAndExcludesLiveReviewer(t *testing.T) {
	r, q, a, b := reviewRetrySetup(t)
	ctx := context.Background()
	_, e := r.RetrySummarizer(ctx, a, q.ReviewID, b, reviewPRServices(t, r))
	if e == nil || !strings.Contains(e.Error(), "no stored agent findings with content") {
		t.Fatal(e)
	}
	row, e := r.o.Reviews.GetReview(ctx, q.ReviewID)
	must(t, e)
	row.Agents[0].Findings = []Finding{{Body: "real content"}}
	row.Agents[0].Status = "pending"
	must(t, r.o.Reviews.SetAgents(ctx, q.ReviewID, row.Agents))
	_, e = r.RetrySummarizer(ctx, a, q.ReviewID, b, reviewPRServices(t, r))
	if e == nil || !strings.Contains(e.Error(), "review is still running") {
		t.Fatal(e)
	}
	if r.o.Manager.LiveCount() != 0 {
		t.Fatal("unadmitted summarize spawned")
	}
}
func TestRuntimePRRetryRequiresOriginalRevisionBeforeAnyGit(t *testing.T) {
	r, q, _, _ := reviewRetrySetup(t)
	ctx := context.Background()
	repo, e := r.o.GitStore.GetRepo(ctx, q.RepoID)
	must(t, e)
	_, e = r.retryCheckout(ctx, repo, q.ReviewID, 9, "-a0", reviewPRServices(t, r))
	if e == nil || !strings.Contains(e.Error(), "review revision is unavailable") {
		t.Fatal(e)
	}
}
func TestRuntimeSummarizerRetryOwnsFreshAttemptBeforePreparation(t *testing.T) {
	r, q, a, b := reviewRetrySetup(t)
	ctx := context.Background()
	row, e := r.o.Reviews.GetReview(ctx, q.ReviewID)
	must(t, e)
	row.Agents[0].Findings = []Finding{{Body: "stored source finding"}}
	must(t, r.o.Reviews.SetAgents(ctx, q.ReviewID, row.Agents))
	reached, proceed := make(chan struct{}), make(chan struct{})
	r.beforeSummaryRetry = func() { close(reached); <-proceed }
	row, e = r.RetrySummarizer(ctx, a, q.ReviewID, b, reviewPRServices(t, r))
	must(t, e)
	<-reached
	if row.Status != ReviewRunning {
		close(proceed)
		t.Fatal(row)
	}
	r.mu.Lock()
	n := len(r.attempts[row.ID])
	r.mu.Unlock()
	if n != 1 {
		close(proceed)
		t.Fatal("missing retry cancel registration", n)
	}
	must(t, r.Cancel(ctx, row.ID))
	close(proceed)
	must(t, r.Close(ctx))
	row, e = r.o.Reviews.GetReview(ctx, row.ID)
	must(t, e)
	if row.Status != ReviewCancelled || r.o.Manager.LiveCount() != 0 {
		t.Fatal(row)
	}
}
