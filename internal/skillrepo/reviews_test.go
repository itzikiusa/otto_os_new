package skillrepo

import (
	"context"
	"otto/internal/skillmodel"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func reviewRepo(t *testing.T) (context.Context, *Reviews, *state.Store) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return ctx, NewReviews(s), s
}
func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func makeReview(t *testing.T, ctx context.Context, r *Reviews) skillmodel.SkillReview {
	t.Helper()
	v, e := r.Create(ctx, "ws1", "fixture", "library", "agents", "", nil)
	must(t, e)
	return v
}
func pendingAgent() skillmodel.SkillReviewAgent {
	return skillmodel.SkillReviewAgent{Name: "reviewer", Provider: "fixture", Status: "pending", Findings: []skillmodel.SkillFinding{}}
}
func claims(t *testing.T, f func() (bool, error)) {
	t.Helper()
	var wg sync.WaitGroup
	answers := make(chan bool, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := f()
			if e != nil {
				t.Error(e)
			}
			answers <- v
		}()
	}
	wg.Wait()
	close(answers)
	n := 0
	for v := range answers {
		if v {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("claims=%d", n)
	}
}
func TestSourceRecoveryTerminalizesOrphanReviewAndFixerWithoutLosingResults(t *testing.T) {
	ctx, r, _ := reviewRepo(t)
	v := makeReview(t, ctx, r)
	a := pendingAgent()
	a.Status = "running"
	sid := "old-session"
	a.SessionID = &sid
	must(t, r.SetAgents(ctx, v.ID, []skillmodel.SkillReviewAgent{a}))
	done := makeReview(t, ctx, r)
	must(t, r.SetStatus(ctx, done.ID, "done", nil))
	must(t, r.SetFix(ctx, done.ID, a))
	n, e := r.FailRunning(ctx)
	must(t, e)
	if n != 2 {
		t.Fatal(n)
	}
	got, e := r.Get(ctx, v.ID)
	must(t, e)
	if got.Status != "error" || got.Agents[0].Status != "error" || *got.Agents[0].SessionID != sid || got.Error == nil || !strings.Contains(*got.Error, "restart") {
		t.Fatalf("%+v", got)
	}
	got, e = r.Get(ctx, done.ID)
	must(t, e)
	if got.Status != "done" || got.FixAgent.Status != "error" {
		t.Fatalf("%+v", got)
	}
	ok, e := r.ClaimFix(ctx, done.ID, a)
	must(t, e)
	if !ok {
		t.Fatal("recovered fixer not retryable")
	}
}
func TestSourceFixerAdmissionIsAtomicAndRejectsCancelledOrMissingReviews(t *testing.T) {
	ctx, r, _ := reviewRepo(t)
	v := makeReview(t, ctx, r)
	a := pendingAgent()
	ok, e := r.ClaimFix(ctx, v.ID, a)
	must(t, e)
	if ok {
		t.Fatal("running admitted")
	}
	must(t, r.SetStatus(ctx, v.ID, "done", nil))
	claims(t, func() (bool, error) { return r.ClaimFix(ctx, v.ID, a) })
	done := a
	done.Status = "done"
	must(t, r.SetFix(ctx, v.ID, done))
	ok, e = r.ClaimFix(ctx, v.ID, a)
	must(t, e)
	if !ok {
		t.Fatal("completed fixer cannot retry")
	}
	must(t, r.SetStatus(ctx, v.ID, "cancelled", nil))
	must(t, r.SetFix(ctx, v.ID, done))
	ok, e = r.ClaimFix(ctx, v.ID, a)
	must(t, e)
	if ok {
		t.Fatal("cancelled admitted")
	}
	must(t, r.Delete(ctx, v.ID))
	ok, e = r.ClaimFix(ctx, v.ID, a)
	must(t, e)
	if ok {
		t.Fatal("missing admitted")
	}
}
func TestSourceRetryAdmissionInvalidatesSummaryAndExcludesApplyUntilPublication(t *testing.T) {
	ctx, r, _ := reviewRepo(t)
	v := makeReview(t, ctx, r)
	a := pendingAgent()
	must(t, r.SetAgents(ctx, v.ID, []skillmodel.SkillReviewAgent{a}))
	s := skillmodel.SkillReviewSummary{Verdict: "Ready", AverageScore: 5, Scorecard: []skillmodel.SkillScoreRow{}, Findings: []skillmodel.SkillFinding{}, PatchPlan: []string{"old instruction"}}
	must(t, r.SetSummary(ctx, v.ID, s))
	must(t, r.SetStatus(ctx, v.ID, "done", nil))
	claims(t, func() (bool, error) { return r.ClaimRetry(ctx, v.ID, 0, a) })
	got, e := r.Get(ctx, v.ID)
	must(t, e)
	if got.Status != "running" || got.Summary != nil {
		t.Fatalf("%+v", got)
	}
	ok, e := r.ClaimFix(ctx, v.ID, a)
	must(t, e)
	if ok {
		t.Fatal("apply admitted before publication")
	}
	must(t, r.SetStatus(ctx, v.ID, "done", nil))
	ok, e = r.ClaimFix(ctx, v.ID, a)
	must(t, e)
	if !ok {
		t.Fatal("apply refused after publication")
	}
	ok, e = r.ClaimRetry(ctx, v.ID, 0, a)
	must(t, e)
	if ok {
		t.Fatal("retry during fixer")
	}
	must(t, r.SetStatus(ctx, v.ID, "cancelled", nil))
	must(t, r.SetStatus(ctx, v.ID, "done", nil))
	got, e = r.Get(ctx, v.ID)
	must(t, e)
	if got.Status != "cancelled" {
		t.Fatal(got.Status)
	}
	ok, e = r.ClaimRetry(ctx, v.ID, 0, a)
	must(t, e)
	if ok {
		t.Fatal("cancelled retry")
	}
}
func TestSourceStaleApplySnapshotCannotClaimAfterRetryPublishesNewSummary(t *testing.T) {
	ctx, r, _ := reviewRepo(t)
	v := makeReview(t, ctx, r)
	a := pendingAgent()
	must(t, r.SetAgents(ctx, v.ID, []skillmodel.SkillReviewAgent{a}))
	s := skillmodel.SkillReviewSummary{Verdict: "Ready", AverageScore: 5, PatchPlan: []string{"obsolete instruction"}}
	must(t, r.SetSummary(ctx, v.ID, s))
	must(t, r.SetStatus(ctx, v.ID, "done", nil))
	old, e := r.Get(ctx, v.ID)
	must(t, e)
	ok, e := r.ClaimRetry(ctx, v.ID, 0, a)
	must(t, e)
	if !ok {
		t.Fatal("retry")
	}
	s.PatchPlan = []string{"new instruction"}
	must(t, r.SetSummary(ctx, v.ID, s))
	must(t, r.SetStatus(ctx, v.ID, "done", nil))
	ok, e = r.ClaimFixSnapshot(ctx, old, a)
	must(t, e)
	if ok {
		t.Fatal("stale snapshot admitted")
	}
	current, e := r.Get(ctx, v.ID)
	must(t, e)
	if current.FixAgent != nil || current.Summary.PatchPlan[0] != "new instruction" {
		t.Fatalf("%+v", current)
	}
	ok, e = r.ClaimFixSnapshot(ctx, current, a)
	must(t, e)
	if !ok {
		t.Fatal("current snapshot refused")
	}
}
func TestSourceRoundTripStaticAgentsSummary(t *testing.T) {
	ctx, r, _ := reviewRepo(t)
	v, e := r.Create(ctx, "ws1", "grill", "bundled", "agents", "focus on trigger precision", func() *string { s := "root"; return &s }())
	must(t, e)
	if v.Status != "running" || v.SkillSource != "bundled" || v.Instructions != "focus on trigger precision" || v.FixAgent != nil {
		t.Fatalf("%+v", v)
	}
	a := pendingAgent()
	a.Provider = "claude"
	summarizer := a
	summarizer.Name = "summarizer"
	must(t, r.SetAgents(ctx, v.ID, []skillmodel.SkillReviewAgent{a, summarizer}))
	a.Status = "done"
	sid := "sess-1"
	a.SessionID = &sid
	a.Findings = []skillmodel.SkillFinding{{Severity: "High", Code: "NO_EXAMPLES", Title: "no examples", Evidence: "SKILL.md", Why: "w", Fix: "f"}}
	must(t, r.SetAgentAt(ctx, v.ID, 0, a))
	stat := skillmodel.SkillStaticReport{Verdict: "Ready with fixes", AverageScore: 4.2, Scorecard: []skillmodel.SkillScoreRow{{Area: "examples", Score: 3, Notes: "n"}}, Findings: []skillmodel.SkillFinding{}}
	must(t, r.SetStatic(ctx, v.ID, stat))
	s := skillmodel.SkillReviewSummary{Verdict: "Ready with fixes", AverageScore: 4.2, Scorecard: []skillmodel.SkillScoreRow{}, Findings: []skillmodel.SkillFinding{}, PatchPlan: []string{"add examples"}}
	must(t, r.SetSummary(ctx, v.ID, s))
	must(t, r.SetStatus(ctx, v.ID, "done", nil))
	fix := a
	fix.Name = "fixer"
	fix.Status = "running"
	fid := "sess-fix"
	fix.SessionID = &fid
	must(t, r.SetFix(ctx, v.ID, fix))
	got, e := r.Get(ctx, v.ID)
	must(t, e)
	if got.Status != "done" || got.Instructions != v.Instructions || got.FixAgent.Status != "running" || *got.FixAgent.SessionID != fid || len(got.Agents) != 2 || got.Agents[0].Status != "done" || *got.Agents[0].SessionID != sid || len(got.Agents[0].Findings) != 1 || got.Agents[1].Status != "pending" || got.StaticReport.Verdict != stat.Verdict || got.Summary.PatchPlan[0] != "add examples" {
		t.Fatalf("%+v", got)
	}
	list, e := r.List(ctx, "ws1")
	must(t, e)
	if len(list) != 1 {
		t.Fatal(len(list))
	}
	must(t, r.Delete(ctx, v.ID))
	if _, e = r.Get(ctx, v.ID); e == nil {
		t.Fatal("deleted exists")
	}
}
