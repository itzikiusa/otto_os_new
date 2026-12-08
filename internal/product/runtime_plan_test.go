package product

import (
	"context"
	"otto/internal/events"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestRuntimePlanPersistsSourceVersionStageHistoryAndFailure(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	s, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "T", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	sub := o.Events.Subscribe()
	defer sub.Close()
	r.persistPlan(ctx, "ws", s, ptr("### Task 1: Build\n- [ ] verify"))
	v, e := o.Repository.LatestPlanVersion(ctx, s.ID)
	if e != nil || v == nil || v.Title != "Implementation Plan" || v.CreatedBy != "owner" || v.Kind != "plan" || v.BodyMD != "### Task 1: Build\n- [ ] verify" {
		t.Fatal(v, e)
	}
	row, e := o.Repository.GetStory(ctx, s.ID)
	if e != nil || row.Stage != "planned" || row.Title != "T" {
		t.Fatal(row, e)
	}
	ev, e := sub.TryRecv()
	if e != nil || ev.(events.ProductChanged).Status != "done" {
		t.Fatal(ev, e)
	}
	r.persistPlan(ctx, "ws", s, nil)
	history, e := o.Repository.ListEvents(ctx, s.ID, ptr("plan"))
	if e != nil || len(history) != 2 {
		t.Fatal(history, e)
	}
	found := false
	for _, event := range history {
		if event.Kind == "plan_error" && event.Summary == "plan generation produced no usable plan (all planning agents failed or returned unparseable/empty output)" {
			found = true
		}
	}
	if !found {
		t.Fatal("source plan failure absent")
	}
}
func TestPlanSessionsRecordDedupedSnapshotsButBroadcastEachRecord(t *testing.T) {
	o, _ := runtimeFixture(t)
	sub := o.Events.Subscribe()
	defer sub.Close()
	s := newPlanSessions(o.Events, "ws", "story", true)
	s.record("one")
	s.record("one")
	s.record("two")
	for _, want := range []int{1, 1, 2} {
		event, e := sub.TryRecv()
		if e != nil {
			t.Fatal(e)
		}
		p := event.(events.PlanRun)
		if p.WorkspaceID != "ws" || p.StoryID != "story" || !p.Interactive || len(p.SessionIDs) != want || p.SessionIDs[0] != "one" {
			t.Fatal(p)
		}
	}
}
func TestAppendApprovedTestsUsesOnlyLatestRunAndValueStringSteps(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	s, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "T", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	old, e := o.Repository.CreateTestcaseRun(ctx, s.ID, "owner")
	if e != nil {
		t.Fatal(e)
	}
	a, e := o.Repository.AddTestcase(ctx, productrepo.NewTestcase{StoryID: s.ID, RunID: old.ID, Title: "OLD", Category: "happy", Priority: "medium", StepsJSON: `{}`})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Repository.UpdateTestcase(ctx, a.ID, productrepo.TestcasePatch{Status: ptr("approved")}); e != nil {
		t.Fatal(e)
	}
	latest, e := o.Repository.CreateTestcaseRun(ctx, s.ID, "owner")
	if e != nil {
		t.Fatal(e)
	}
	b, e := o.Repository.AddTestcase(ctx, productrepo.NewTestcase{StoryID: s.ID, RunID: latest.ID, Title: "KEEP", Category: "edge", Priority: "high", StepsJSON: `{"preconditions":[7,"pre"],"steps":[false,"do"],"expected":" done "}`})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Repository.UpdateTestcase(ctx, b.ID, productrepo.TestcasePatch{Status: ptr("approved")}); e != nil {
		t.Fatal(e)
	}
	md := r.appendApprovedTests(ctx, s.ID, "base")
	if strings.Contains(md, "OLD") || !strings.Contains(md, "### KEEP (edge, high)") || !strings.Contains(md, "- pre") || !strings.Contains(md, "2. do") || !strings.Contains(md, "**Expected:**  done ") {
		t.Fatalf("source latest/Value behavior %q", md)
	}
	for _, raw := range []string{"", `{}`, `{"plan_markdown":"  "}`, `{"plan_markdown":7}`} {
		if p := parsePlan(&raw); p != nil {
			t.Fatalf("invalid plan accepted %s", raw)
		}
	}
	raw := `{"plan_markdown":"  # Plan  "}`
	if p := parsePlan(&raw); p == nil || *p != "  # Plan  " {
		t.Fatal("valid source plan trimmed")
	}
}
