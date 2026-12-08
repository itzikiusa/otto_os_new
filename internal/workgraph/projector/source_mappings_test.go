package projector

import (
	"fmt"
	"math"
	"otto/internal/automation"
	"otto/internal/productrepo"
	"otto/internal/review"
	"otto/internal/swarmrepo"
	"otto/internal/workflows"
	"otto/internal/workgraph"
	"testing"
)

func TestSourceWorkflowStatusChangesAndBoundedLiveRetention(t *testing.T) {
	live := liveState{}
	if !runStatusChanged(&live, "r1", "running") {
		t.Fatal("first running")
	}
	for range 100 {
		if runStatusChanged(&live, "r1", "running") {
			t.Fatal("source skips log progress")
		}
	}
	if !runStatusChanged(&live, "r1", "success") || len(live.runStatus) != 0 {
		t.Fatal("settled ID retained")
	}
	if !runStatusChanged(&live, "r1", "success") {
		t.Fatal("source forgets settled IDs")
	}
	for _, id := range []string{"r2", "r3"} {
		if !runStatusChanged(&live, id, "pending") {
			t.Fatal(id)
		}
	}
	if runStatusChanged(&live, "r2", "pending") {
		t.Fatal("distinct active IDs")
	}
	for _, status := range []string{"success", "error", "canceled"} {
		runStatusChanged(&live, "end", "running")
		if !runStatusChanged(&live, "end", status) {
			t.Fatal(status)
		}
		if _, ok := live.runStatus["end"]; ok {
			t.Fatal(status)
		}
	}
	live = liveState{}
	for i := range 4096 {
		if !runStatusChanged(&live, fmt.Sprint(i), "running") {
			t.Fatal(i)
		}
	}
	if len(live.runStatus) != 4096 {
		t.Fatal(len(live.runStatus))
	}
	runStatusChanged(&live, "new", "pending")
	if len(live.runStatus) != 1 || live.runStatus["new"] != "pending" {
		t.Fatal("source cap clears before insert", len(live.runStatus))
	}
}
func TestSourcePRIdentityAndSettledStatusAssertions(t *testing.T) {
	for n, want := range map[uint64]string{1: "repo1:1", 42: "repo1:42", math.MaxUint64: "repo1:18446744073709551615"} {
		got := prSourceKey("repo1", n)
		if got == nil || *got != want {
			t.Fatal(n, got)
		}
	}
	if prSourceKey("repo1", 0) != nil {
		t.Fatal("local review invented PR0")
	}
	for _, status := range []workgraph.WorkStatus{workgraph.StatusRunning, workgraph.StatusPending, workgraph.StatusWaiting} {
		if prItemStatus(status) != workgraph.StatusRunning {
			t.Fatal(status)
		}
	}
	for _, status := range []workgraph.WorkStatus{workgraph.StatusSucceeded, workgraph.StatusFailed, workgraph.StatusCancelled, workgraph.StatusBlocked, workgraph.StatusDone} {
		if prItemStatus(status) != workgraph.StatusDone {
			t.Fatal(status)
		}
	}
}
func TestSourceTypedParentMappingPreservesKindsOwnersCostsAndContext(t *testing.T) {
	branch, tree, summary := "private/branch", "/private/tree", "private summary"
	loop := automation.GoalLoop{ID: "g", WorkspaceID: "w", Name: "private loop", CreatedBy: "u", RepoPath: "/r", Status: automation.GoalPaused, Phase: automation.PhasePlanning, CurrentIteration: 3, ProgressPct: 41, CostUSD: 1.25, Branch: &branch, WorktreePath: &tree, Summary: &summary}
	g := goalUpsert(loop)
	if g.Kind != workgraph.KindGoalLoop || g.SourceID != "g" || g.Status != workgraph.StatusWaiting || g.Owner == nil || *g.Owner != "u" || g.OwnerKind != workgraph.ActorUser || g.Goal == nil || *g.Goal != loop.Name || g.CostSoFar == nil || *g.CostSoFar != 1.25 || g.ContextSummary == nil || *g.ContextSummary != "Goal loop · phase planning, iteration 3 (41%)" {
		t.Fatal(g)
	}
	run := workflows.RunHead{ID: "run", WorkspaceID: "w", Status: "error", Error: &summary, NodeCount: ptr(uint32(5))}
	w := workflowUpsert(run, nil)
	if w.Title != "Workflow run" || w.Goal == nil || *w.Goal != "Workflow" || w.ContextSummary == nil || *w.ContextSummary != "Workflow run · 5 nodes" || w.Owner != nil || w.OwnerKind != workgraph.ActorSystem || w.CostSoFar == nil || *w.CostSoFar != 0 || w.Status != workgraph.StatusFailed {
		t.Fatal(w)
	}
	eventNodes := uint32(9)
	w = workflowUpsert(run, &eventNodes)
	if *w.ContextSummary != "Workflow run · 9 nodes" {
		t.Fatal(w)
	}
	project := swarmrepo.SwarmProject{ID: "p", WorkspaceID: "w", Name: "private swarm", Status: "active", CreatedBy: "creator", Description: "", GoalMD: &summary, RepoPath: &tree}
	s := swarmUpsert(project, ptr(2.5))
	if s.Kind != workgraph.KindSwarm || s.OwnerKind != workgraph.ActorAgent || s.CostSoFar == nil || *s.CostSoFar != 2.5 || s.ContextSummary == nil || *s.ContextSummary != "Swarm project · no description" {
		t.Fatal(s)
	}
	story := productrepo.ProductStory{ID: "story", WorkspaceID: "w", Title: "private product", SourceKind: "jira", Stage: "closed", CreatedBy: "creator", CWD: &tree}
	p := productUpsert(story)
	if p.Kind != workgraph.KindProductStory || p.Status != workgraph.StatusDone || p.OwnerKind != workgraph.ActorUser || p.Goal != nil || p.CostSoFar == nil || *p.CostSoFar != 0 || p.ContextSummary == nil || *p.ContextSummary != "jira story · stage closed" {
		t.Fatal(p)
	}
	r := review.Review{ID: "review", RepoID: "repo", PRNumber: 42, Status: review.ReviewDone, SummaryMD: &summary}
	reviewItem := reviewUpsert("w", r, ptr("private-repo"))
	if reviewItem.Title != "Review · private-repo PR #42" || reviewItem.Owner != nil || reviewItem.OwnerKind != workgraph.ActorAgent || reviewItem.CostSoFar != nil || reviewItem.ResultSummary == nil || *reviewItem.ResultSummary != summary {
		t.Fatal(reviewItem)
	}
	pr := reviewPRUpsert("w", r, nil)
	if pr == nil || pr.Title != "PR #42 · repo" || pr.SourceID != "repo:42" || pr.Status != workgraph.StatusDone || pr.OwnerKind != workgraph.ActorSystem || pr.CostSoFar == nil || *pr.CostSoFar != 0 {
		t.Fatal(pr)
	}
	r.PRNumber = 0
	if reviewPRUpsert("w", r, nil) != nil {
		t.Fatal("local review invented PR")
	}
}
