//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"otto/internal/gitservice"
	"otto/internal/review"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Wrapping the actual cancel func only pauses the Close goroutine at the same
// point where it could be descheduled. No stage/provider/cleanup result is
// replaced: an already-admitted stage claims and records its actual review.
func TestReviewCloseIncludesClaimFromAlreadyAdmittedStage(t *testing.T) {
	runtime, run := completeRunFixture(t, filepath.Join(t.TempDir(), "must-never-execute"))
	ctx := context.Background()
	repo, e := runtime.o.Service.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: run.WorkspaceID, Name: "private closing window", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	stage, done, e := runtime.admit(ctx)
	if e != nil {
		t.Fatal(e)
	}
	var doneOnce sync.Once
	releaseStage := func() { doneOnce.Do(done) }
	defer releaseStage()
	beforeCancel, continueCancel := make(chan struct{}), make(chan struct{})
	var continueOnce sync.Once
	resumeClose := func() { continueOnce.Do(func() { close(continueCancel) }) }
	defer resumeClose()
	cancel := runtime.cancel
	runtime.cancel = func() { close(beforeCancel); <-continueCancel; cancel() }
	closed := make(chan struct{})
	go func() { defer close(closed); runtime.Close() }()
	select {
	case <-beforeCancel:
	case <-time.After(time.Second):
		t.Fatal("close did not reach cancellation boundary")
	}
	_, retire, ok := runtime.engine.claim(run.ID)
	if !ok {
		t.Fatal("already-admitted stage lost its pre-cancellation claim")
	}
	defer retire()
	child, e := runtime.reviews.CreateReview(ctx, repo.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	if e = runtime.o.Service.repo.SetFields(ctx, run.ID, Patch{RepoID: &repo.ID, ReviewID: &child.ID}); e != nil {
		t.Fatal(e)
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer releaseStage()
		defer retire()
		_, _, _, _ = runtime.pollReview(stage, child.ID, 3600)
	}()
	resumeClose()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not join admitted stage")
	}
	<-finished
	got, e := runtime.reviews.GetReview(ctx, child.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got.Status != review.ReviewCancelled {
		t.Fatalf("Close snapshot missed admitted stage's pre-cancel claim: %s", got.Status)
	}
}
