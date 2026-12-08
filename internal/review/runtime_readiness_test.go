//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"bytes"
	"context"
	"fmt"
	"otto/internal/auth"
	"otto/internal/findingsrepo"
	"testing"
)

func TestReviewReadinessUsesWorkflowStatusAxisAndUnknownProviderFacts(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	repo, e := r.o.GitStore.GetRepo(ctx, q.RepoID)
	must(t, e)
	users, e := r.o.Users.List(ctx)
	must(t, e)
	caller := auth.Context{RealUser: users[0], EffectiveUser: users[0]}
	for i, status := range []string{"open", "accepted", "fixed", "verified", "false_positive", "waived"} {
		f, _, e := r.o.Findings.Upsert(ctx, findingsrepo.NewFinding{ReviewID: q.ReviewID, WorkspaceID: q.WorkspaceID, RepoID: q.RepoID, Severity: "high", Title: status, Body: status, Reviewer: "fixture", Fingerprint: fmt.Sprint(i), RunID: q.ReviewID})
		must(t, e)
		_, e = r.o.Reviews.store.Writer.ExecContext(ctx, `UPDATE review_findings SET status=?,state='resolved' WHERE id=?`, status, f.ID)
		must(t, e)
	}
	row, e := r.o.Reviews.GetReview(ctx, q.ReviewID)
	must(t, e)
	got, e := r.ComputeReadiness(ctx, caller, repo, 9, &row, reviewPRServices(t, r))
	must(t, e)
	if got.Review == nil || got.Review.UnresolvedTotal != 3 || got.Review.UnresolvedBlockerCount != 3 || got.Review.TotalFindings != 6 {
		t.Fatal(got)
	}
	if got.CIStatus != "none" || got.Approvals != 0 || got.Mergeable != nil || got.Unpushed != nil || got.BranchFreshness != "unknown" || got.Conflicts {
		t.Fatal(got)
	}
	none, e := r.ComputeReadiness(ctx, caller, repo, 9, nil, reviewPRServices(t, r))
	must(t, e)
	if none.Review != nil {
		t.Fatal("unreviewed PR acquired invented review", none)
	}
}
func TestReviewHTTPReadinessPreservesViewerAndFlattenedReviewShape(t *testing.T) {
	f := newReviewHTTPFixture(t)
	w := f.call("GET", "/api/v1/reviews/"+f.q.ReviewID+"/merge-readiness", "viewer", "")
	reviewHTTPStatus(t, w, 200)
	if !bytes.Contains(w.Body.Bytes(), []byte(`"resolved_count":`)) {
		t.Fatal(w.Body.String())
	}
	reviewHTTPStatus(t, f.call("GET", "/api/v1/repos/"+f.q.RepoID+"/prs/99/readiness", "outsider", ""), 403)
	w = f.call("GET", "/api/v1/repos/"+f.q.RepoID+"/prs/99/readiness", "viewer", "")
	reviewHTTPStatus(t, w, 200)
	if !bytes.Contains(w.Body.Bytes(), []byte(`"review":null`)) {
		t.Fatal(w.Body.String())
	}
}
