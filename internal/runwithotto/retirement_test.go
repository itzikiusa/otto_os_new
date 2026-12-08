//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
)

func ownsRun(r *Runtime, id string) bool {
	for _, owned := range r.engine.ids() {
		if owned == id {
			return true
		}
	}
	return false
}
func TestRetirementDropsOnlyTerminalRunAfterActualChildJoin(t *testing.T) {
	r, run := completeRunFixture(t, filepath.Join(t.TempDir(), "must-not-execute"))
	ctx := context.Background()
	_, release, ok := r.engine.claim(run.ID)
	if !ok {
		t.Fatal("claim")
	}
	release()
	if e := r.o.Service.repo.SetStatus(ctx, run.ID, StatusCompleted); e != nil {
		t.Fatal(e)
	}
	r.retireCompletedOwnership(ctx)
	if ownsRun(r, run.ID) {
		t.Fatal("terminal history without children retained")
	}
	repo, e := r.o.Service.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: "ws", Name: "owned", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	child, e := r.reviews.CreateReview(ctx, repo.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.o.Service.repo.SetFields(ctx, run.ID, Patch{ReviewID: &child.ID}); e != nil {
		t.Fatal(e)
	}
	_, release, ok = r.engine.claim(run.ID)
	if !ok {
		t.Fatal("fresh claim")
	}
	release()
	r.retireCompletedOwnership(ctx)
	if !ownsRun(r, run.ID) {
		t.Fatal("running actual review lost teardown ownership")
	}
	if e = r.o.Reviews.Cancel(ctx, child.ID); e != nil {
		t.Fatal(e)
	}
	if e = r.o.Reviews.WaitForReview(ctx, child.ID); e != nil {
		t.Fatal(e)
	}
	r.retireCompletedOwnership(ctx)
	if ownsRun(r, run.ID) {
		t.Fatal("joined terminal child retained completed history")
	}
}
func TestRetirementPreservesActiveAndCancelledInflightClaims(t *testing.T) {
	r, run := completeRunFixture(t, filepath.Join(t.TempDir(), "must-not-execute"))
	ctx := context.Background()
	_, release, ok := r.engine.claim(run.ID)
	if !ok {
		t.Fatal("claim")
	}
	if e := r.o.Service.repo.SetStatus(ctx, run.ID, StatusCancelled); e != nil {
		t.Fatal(e)
	}
	r.engine.Cancel(run.ID)
	r.retireCompletedOwnership(ctx)
	if !ownsRun(r, run.ID) || !r.engine.IsInflight(run.ID) {
		t.Fatal("cancelled stage was forgotten before retirement")
	}
	release()
	if e := r.o.Service.repo.SetStatus(ctx, run.ID, StatusProving); e != nil {
		t.Fatal(e)
	}
	r.retireCompletedOwnership(ctx)
	if !ownsRun(r, run.ID) {
		t.Fatal("nonterminal run lost ownership")
	}
	if e := r.o.Service.repo.SetStatus(ctx, run.ID, StatusCancelled); e != nil {
		t.Fatal(e)
	}
	r.retireCompletedOwnership(ctx)
	if ownsRun(r, run.ID) {
		t.Fatal("retired cancelled row without children retained")
	}
}
