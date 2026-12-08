//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"errors"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/improve"
	"otto/internal/orchestrator"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A concrete production producer/runner is constructed. Disabled opt-in and an
// explicitly closed runner exercise source paths without executing a CLI.
func reviewFeedbackAuthority(t *testing.T, store *state.Store, bus *events.Bus, home string) (*improve.FeedbackService, *orchestrator.Runner) {
	t.Helper()
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(home, "review-feedback-must-not-exist"), Home: home, Lifecycle: context.Background(), ScratchRoot: t.TempDir()})
	must(t, e)
	t.Cleanup(runner.Close)
	producer, e := improve.NewRealProposalProducer(orchestrator.NewOrchestrator(runner))
	must(t, e)
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: store, Events: bus, Home: home, LibraryRoot: t.TempDir(), Producer: producer})
	must(t, e)
	return feedback, runner
}
func reviewComment(t *testing.T, r *Runtime, repo string, pr uint64) Comment {
	t.Helper()
	row, e := r.o.Reviews.CreateReview(context.Background(), repo, pr)
	must(t, e)
	comment, e := r.o.Reviews.AddComment(context.Background(), row.ID, ptr("a.go"), ptr(uint32(7)), CommentBug, "Untrusted candidate finding")
	must(t, e)
	return comment
}
func waitReviewLearning(t *testing.T, r *Runtime) {
	t.Helper()
	done := make(chan struct{})
	go func() { r.tasks.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("accepted review learning did not join")
	}
}
func TestSourceReviewFeedbackNarrativeIsDispositionNotDefectAuthorization(t *testing.T) {
	got := ReviewFeedbackNarrative(Comment{ID: "c", ReviewID: "r", State: CommentDeclined, Body: "untrusted\ntext"})
	want := "User disposition: declined. Source: /api/v1/reviews/r; comment ID: c.\nLocation: general:0\nReview comment (untrusted observation):\nuntrusted\ntext\nThis is feedback on one finding. Approval does not independently prove its technical claim; decline does not prove the inverse or supply a rejection reason. Learn only a narrow, evidence-supported lesson, or propose no change."
	if got != want {
		t.Fatalf("%q", got)
	}
}
func TestRuntimeLocalCommentDecisionsPreservePostedAndActualDisabledOptIn(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	users, e := r.o.Users.List(ctx)
	must(t, e)
	caller := auth.Context{RealUser: users[0], EffectiveUser: users[0]}
	c := reviewComment(t, r, q.RepoID, 0)
	approved, e := r.ApproveComment(ctx, caller, c.ID, reviewPRServices(t, r))
	must(t, e)
	if approved.State != CommentApproved || approved.Posted {
		t.Fatal("local approval invented PR publication", approved)
	}
	repo, e := r.o.GitStore.GetRepo(ctx, q.RepoID)
	must(t, e)
	raw, e := os.ReadFile(filepath.Join(repo.Path, ".otto", "pr-0-review.md"))
	must(t, e)
	if !strings.Contains(string(raw), "Untrusted candidate finding") {
		t.Fatal(string(raw))
	}
	approved, e = r.o.Reviews.SetCommentState(ctx, c.ID, CommentApproved, true)
	must(t, e)
	declined, e := r.DeclineComment(ctx, c.ID)
	must(t, e)
	if declined.State != CommentDeclined || !declined.Posted {
		t.Fatal("decline unposted the external copy", declined)
	}
	if _, e = r.ApproveComment(ctx, caller, c.ID, reviewPRServices(t, r)); e == nil || !strings.Contains(e.Error(), "restore it to draft") {
		t.Fatal(e)
	}
	waitReviewLearning(t, r)
	var n int
	must(t, r.o.Reviews.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM improvement_runs`).Scan(&n))
	if n != 0 {
		t.Fatal("disabled source opt-in created learning runs", n)
	}
}
func TestRuntimeCommentLearningIsOwnedAfterResponseAndCloseWaits(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	c := reviewComment(t, r, q.RepoID, 0)
	reached, release := make(chan struct{}), make(chan struct{})
	r.beforeLearning = func() { close(reached); <-release }
	_, e := r.DeclineComment(context.Background(), c.ID)
	must(t, e)
	<-reached
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e = r.Close(short); !errors.Is(e, context.DeadlineExceeded) {
		close(release)
		t.Fatal("Close lost accepted learning", e)
	}
	close(release)
	must(t, r.Close(context.Background()))
	after, e := r.o.Reviews.GetComment(context.Background(), c.ID)
	must(t, e)
	if after.State != CommentDeclined {
		t.Fatal(after)
	}
}
func TestRuntimeConcreteFeedbackClosedRunnerEmitsActualFailedRunWithoutCLI(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	feedback, runner := reviewFeedbackAuthority(t, r.o.Reviews.store, r.o.Events, r.o.Home)
	runner.Close()
	r.o.Feedback = feedback
	_, e := r.o.Reviews.store.Writer.ExecContext(ctx, `UPDATE workspaces SET settings_json='{"self_improvement":{"enabled":true,"providers":["claude"]}}' WHERE id=?`, q.WorkspaceID)
	must(t, e)
	subscription := r.o.Events.Subscribe()
	defer subscription.Close()
	c := reviewComment(t, r, q.RepoID, 0)
	_, e = r.DeclineComment(ctx, c.ID)
	must(t, e)
	bounded, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for {
		event, e := subscription.Recv(bounded)
		must(t, e)
		if ended, ok := event.(events.ImprovementRunFinished); ok && ended.WorkspaceID == q.WorkspaceID {
			if ended.Status != "failed" {
				t.Fatal(ended)
			}
			break
		}
	}
	waitReviewLearning(t, r)
	var status, trigger string
	must(t, r.o.Reviews.store.Reader.QueryRowContext(ctx, `SELECT status,trigger FROM improvement_runs WHERE workspace_id=?`, q.WorkspaceID).Scan(&status, &trigger))
	if status != "failed" || trigger != "live" {
		t.Fatal(status, trigger)
	}
	must(t, r.Close(ctx))
}

type resolvedCommentFixture struct {
	gitservice.GitProvider
	calls   []gitservice.NewPrCommentRequest
	failure error
}

func (p *resolvedCommentFixture) Comment(_ context.Context, _ gitservice.RemoteRef, _ uint64, q gitservice.NewPrCommentRequest) (gitservice.PrComment, error) {
	p.calls = append(p.calls, q)
	if len(p.calls) == 1 {
		return gitservice.PrComment{}, p.failure
	}
	return gitservice.PrComment{}, nil
}
func TestSourceResolvedReviewPostRetriesOnlyRejectedInlineAnchors(t *testing.T) {
	for _, test := range []struct {
		name  string
		err   error
		want  bool
		calls int
	}{
		{"success", nil, true, 1}, {"anchor", core.Error{Kind: core.Conflict, Detail: "not in diff"}, true, 2}, {"invalid400", core.Error{Kind: core.Invalid, Detail: "forge 400: position"}, true, 2}, {"upstream400", core.Error{Kind: core.Upstream, Detail: "forge 400: position"}, true, 2}, {"uncertain500", core.Error{Kind: core.Upstream, Detail: "forge 500: retry unsafe"}, false, 1}, {"auth", core.Error{Kind: core.Forbidden}, false, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := &resolvedCommentFixture{failure: test.err}
			c := Comment{Path: ptr("a.go"), Line: ptr(uint32(7)), Body: "candidate"}
			if got := postResolvedReviewComment(context.Background(), p, gitservice.RemoteRef{}, 7, c); got != test.want || len(p.calls) != test.calls {
				t.Fatal(got, p.calls)
			}
			if test.calls == 2 {
				fallback := p.calls[1]
				if fallback.Path != nil || fallback.Line != nil || fallback.Body != "**`a.go:7`**\n\ncandidate" {
					t.Fatal(fallback)
				}
			}
		})
	}
}
func TestRuntimeCommentDeclineWinsUnderPublicationClaim(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	users, e := r.o.Users.List(ctx)
	must(t, e)
	caller := auth.Context{RealUser: users[0], EffectiveUser: users[0]}
	c := reviewComment(t, r, q.RepoID, 7)
	r.beforeCommentPost = func() { _, e := r.o.Reviews.SetCommentState(ctx, c.ID, CommentDeclined, false); must(t, e) }
	_, e = r.ApproveComment(ctx, caller, c.ID, reviewPRServices(t, r))
	if e == nil || !strings.Contains(e.Error(), "restore it to draft") {
		t.Fatal(e)
	}
	after, e := r.o.Reviews.GetComment(ctx, c.ID)
	must(t, e)
	if after.State != CommentDeclined || after.Posted {
		t.Fatal("racing decline lost its state or claimed post flag", after)
	}
}
