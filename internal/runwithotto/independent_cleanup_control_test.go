//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"otto/internal/gitservice"
	"otto/internal/review"
	"path/filepath"
	"testing"
)

// Positive control for the review-ownership regression: the exact concrete
// owner can cancel a captured child's database lifecycle, and must preserve a
// separate review that this Run runtime never accepted.
func TestReviewCloseCapturedChildPreservesUnownedReview(t *testing.T) {
	runtime, run := completeRunFixture(t, filepath.Join(t.TempDir(), "must-never-execute"))
	ctx := context.Background()
	repo, e := runtime.o.Service.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: run.WorkspaceID, Name: "private captured owner", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	owned, e := runtime.reviews.CreateReview(ctx, repo.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	other, e := runtime.reviews.CreateReview(ctx, repo.ID, 1)
	if e != nil {
		t.Fatal(e)
	}
	if e = runtime.o.Service.repo.SetFields(ctx, run.ID, Patch{RepoID: &repo.ID, ReviewID: &owned.ID}); e != nil {
		t.Fatal(e)
	}
	stage, done, e := runtime.admit(ctx)
	if e != nil {
		t.Fatal(e)
	}
	_, retire, ok := runtime.engine.claim(run.ID)
	if !ok {
		t.Fatal("claim not admitted")
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer done()
		defer retire()
		_, _, _, _ = runtime.pollReview(stage, owned.ID, 3600)
	}()
	runtime.Close()
	<-finished
	got, e := runtime.reviews.GetReview(ctx, owned.ID)
	if e != nil || got.Status != review.ReviewCancelled {
		t.Fatal("captured child's actual review owner did not cancel", got.Status, e)
	}
	untouched, e := runtime.reviews.GetReview(ctx, other.ID)
	if e != nil || untouched.Status != review.ReviewRunning {
		t.Fatal("Run close took over an unrelated review", untouched.Status, e)
	}
}
