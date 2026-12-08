//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"otto/internal/gitservice"
	"otto/internal/review"
	"path/filepath"
	"testing"
)

// Exact two predicates from pinned run_engine.rs:1079 source case
// cancelling_a_failed_parent_retires_its_running_review. Actual shared services
// and private SQLite only: the review row has no spawned reviewer/session.
func TestReviewSourceFailedParentKeepsOutcomeAndRetiresReview(t *testing.T) {
	runtime, run := completeRunFixture(t, filepath.Join(t.TempDir(), "must-never-execute"))
	ctx := context.Background()
	repo, e := runtime.o.Service.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: run.WorkspaceID, Name: "private failed parent", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	child, e := runtime.reviews.CreateReview(ctx, repo.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	if e = runtime.o.Service.repo.SetFields(ctx, run.ID, Patch{RepoID: &repo.ID, ReviewID: &child.ID}); e != nil {
		t.Fatal(e)
	}
	if _, e = runtime.o.Service.repo.SetError(ctx, run.ID, "previous deadline"); e != nil {
		t.Fatal(e)
	}
	cancelled, e := runtime.Cancel(ctx, run.ID)
	if e != nil {
		t.Fatal(e)
	}
	if cancelled.Status != StatusFailed {
		t.Fatalf("source failed parent's outcome changed: %s", cancelled.Status)
	}
	got, e := runtime.reviews.GetReview(ctx, child.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got.Status != review.ReviewCancelled {
		t.Fatalf("failed parent's actual review not retired: %s", got.Status)
	}
}
