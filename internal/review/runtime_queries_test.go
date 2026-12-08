//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"otto/internal/findingsrepo"
	"strings"
	"testing"
)

func TestRuntimeQueryCountsUseSourceVocabulariesAndOpenAxes(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	severities := []string{"bug", "warn", "info", "critical", "high", "major", "medium", "minor", "low", "unknown"}
	for i, severity := range severities {
		path := ptr("a.rs")
		line := int64(i + 1)
		_, _, e := r.o.Findings.Upsert(ctx, findingsrepo.NewFinding{ReviewID: q.ReviewID, WorkspaceID: q.WorkspaceID, RepoID: q.RepoID, PRNumber: &q.PRNumber, Path: path, Line: &line, Severity: severity, Title: severity, Body: "\n  " + strings.Repeat("é", 142) + "\n later", Evidence: "private", Reviewer: "review", Fingerprint: severity, RunID: q.ReviewID})
		must(t, e)
		_, e = r.o.Reviews.store.Writer.ExecContext(ctx, "UPDATE review_findings SET severity=? WHERE review_id=? AND fingerprint=?", severity, q.ReviewID, severity)
		must(t, e)
	}
	total, open, blocker := r.ReviewFindingsCounts(ctx, q.ReviewID)
	if total != 10 || open != 10 || blocker != 4 {
		t.Fatal(total, open, blocker)
	}
	bug, warn, info := r.ReviewOpenCountsBySeverity(ctx, q.ReviewID)
	if bug != 3 || warn != 5 || info != 2 {
		t.Fatal(bug, warn, info)
	}
	briefs := r.ReviewFindingBriefs(ctx, q.ReviewID, 1)
	if len(briefs) != 1 || !strings.HasPrefix(briefs[0], "🔴 "+strings.Repeat("é", 140)+"… (`a.rs:") {
		t.Fatal(briefs)
	}
	_, e := r.o.Findings.SetState(ctx, q.ReviewID, "bug", findingsrepo.StateResolved, nil)
	must(t, e)
	total, open, blocker = r.ReviewFindingsCounts(ctx, q.ReviewID)
	if total != 10 || open != 9 || blocker != 3 {
		t.Fatal(total, open, blocker)
	}
	if got := r.ReviewFindingBriefs(ctx, q.ReviewID, 0); len(got) != 0 {
		t.Fatal(got)
	}
}
