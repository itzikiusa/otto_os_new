package skillreview

import (
	"context"
	"otto/internal/skillmodel"
	"testing"
)

func TestSourceRetriedFindingsReplaceSummaryUsedByApply(t *testing.T) {
	r, _, ws := runtimeFixture(t)
	ctx := context.Background()
	v, e := r.o.Reviews.Create(ctx, ws.ID, "fixture", "library", "agents", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	report := skillmodel.SkillStaticReport{Verdict: "Ready", AverageScore: 5}
	if e = r.o.Reviews.SetStatic(ctx, v.ID, report); e != nil {
		t.Fatal(e)
	}
	finding := func(s string) skillmodel.SkillFinding {
		return skillmodel.SkillFinding{Severity: "High", Code: "FIX", Title: s, Evidence: "SKILL.md", Why: "reason", Fix: s}
	}
	if e = r.o.Reviews.SetSummary(ctx, v.ID, mergeSummary(report, []skillmodel.SkillFinding{finding("old finding")})); e != nil {
		t.Fatal(e)
	}
	if e = r.o.Reviews.SetAgents(ctx, v.ID, []skillmodel.SkillReviewAgent{{Name: "reviewer", Provider: "fixture", Status: "done", Findings: []skillmodel.SkillFinding{finding("new finding")}}}); e != nil {
		t.Fatal(e)
	}
	if e = r.refreshAfterRetry(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	after, e := r.o.Reviews.Get(ctx, v.ID)
	if e != nil {
		t.Fatal(e)
	}
	if after.Status != "done" || after.Summary == nil || len(after.Summary.Findings) != 1 || after.Summary.Findings[0].Title != "new finding" || len(after.Summary.PatchPlan) != 1 || after.Summary.PatchPlan[0] != "new finding" {
		t.Fatalf("%+v", after)
	}
}
func TestRetryAndApplyValidateBeforeAnyProviderCanStart(t *testing.T) {
	r, u, ws := runtimeFixture(t)
	ctx := context.Background()
	v, e := r.o.Reviews.Create(ctx, ws.ID, "fixture", "library", "agents", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Retry(ctx, u, v.ID, 0); e == nil {
		t.Fatal("missing agent accepted")
	}
	if e = r.o.Reviews.SetAgents(ctx, v.ID, []skillmodel.SkillReviewAgent{{Name: "summarizer", Provider: "fixture", Status: "pending"}}); e != nil {
		t.Fatal(e)
	}
	if _, e = r.Retry(ctx, u, v.ID, 0); e == nil {
		t.Fatal("summarizer retry")
	}
	if _, e = r.Apply(ctx, u, v.ID, skillmodel.ApplySkillFixReq{}); e == nil {
		t.Fatal("running apply")
	}
	if e = r.o.Reviews.SetStatus(ctx, v.ID, "done", nil); e != nil {
		t.Fatal(e)
	}
	if _, e = r.Apply(ctx, u, v.ID, skillmodel.ApplySkillFixReq{}); e == nil {
		t.Fatal("no findings apply")
	}
	var n int
	if e = r.o.Store.Reader.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}
