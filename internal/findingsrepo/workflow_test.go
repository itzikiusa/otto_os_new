package findingsrepo

import (
	"context"
	"encoding/json"
	"otto/internal/events"
	"otto/internal/findingmodel"
	"otto/internal/identity"
	"otto/internal/reporules"
	"otto/internal/workspaces"
	"testing"
)

func findingWorkflowFixture(t *testing.T) (*Workflow, *Repository, *Events, identity.User) {
	t.Helper()
	store, repo := fixture(t)
	bus, _ := events.NewBus(32)
	t.Cleanup(bus.Close)
	ev := NewEvents(store)
	service, e := NewWorkflow(WorkflowOptions{Store: store, Findings: repo, FindingEvents: ev, Rules: reporules.New(store), Workspaces: workspaces.New(store), Bus: bus})
	if e != nil {
		t.Fatal(e)
	}
	return service, repo, ev, identity.User{ID: "root", DisplayName: "Human actor", IsRoot: true}
}
func TestSourceFindingTriageAuditAndRole(t *testing.T) {
	s, r, ev, user := findingWorkflowFixture(t)
	ctx := context.Background()
	f, _, e := r.Upsert(ctx, sample("triage"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Accept(ctx, identity.User{ID: "unrelated"}, f.ID); e == nil {
		t.Fatal("workspace role bypass")
	}
	got, e := s.Accept(ctx, user, f.ID)
	if e != nil || got.Status != findingmodel.StatusAccepted {
		t.Fatal(got, e)
	}
	timeline, e := ev.ListForFinding(ctx, f.ID)
	if e != nil || len(timeline) != 1 || timeline[0].Actor != "Human actor" || timeline[0].Kind != "accepted" || timeline[0].FromStatus == nil || *timeline[0].FromStatus != "open" {
		t.Fatal(timeline, e)
	}
	var detail map[string]any
	if e = json.Unmarshal(timeline[0].Detail, &detail); e != nil || len(detail) != 0 {
		t.Fatal(detail, e)
	}
	reason := "accepted risk"
	got, e = s.Waive(ctx, user, f.ID, &reason)
	if e != nil || got.Status != findingmodel.StatusWaived {
		t.Fatal(got, e)
	}
	d, e := s.Detail(ctx, user, f.ID)
	if e != nil || len(d.Events) != 2 || d.Finding.ID != f.ID {
		t.Fatal(d, e)
	}
}
func TestSourceFindingApprovalAndRuleFallback(t *testing.T) {
	s, r, ev, user := findingWorkflowFixture(t)
	ctx := context.Background()
	f, _, e := r.Upsert(ctx, sample("approval"))
	if e != nil {
		t.Fatal(e)
	}
	got, e := s.RequireApproval(ctx, user, f.ID)
	if e != nil || !got.RequiresHumanApproval {
		t.Fatal(got, e)
	}
	got, e = s.Approve(ctx, user, f.ID, "accept", nil)
	if e != nil || got.Status != findingmodel.StatusAccepted || got.RequiresHumanApproval || got.ApprovedBy == nil || *got.ApprovedBy != "Human actor" || got.ApprovalDecision == nil || *got.ApprovalDecision != "approved" {
		t.Fatal(got, e)
	}
	blank := "  "
	rule, e := s.ToRepoRule(ctx, user, f.ID, RepoRuleRequest{Title: &blank, Body: &blank})
	if e != nil || rule.Title != f.Title || rule.Body != "parameterize" || rule.SourceFindingID == nil || *rule.SourceFindingID != f.ID {
		t.Fatal(rule, e)
	}
	current, e := r.GetFull(ctx, f.ID)
	if e != nil || current.RepoRuleID == nil || *current.RepoRuleID != rule.ID {
		t.Fatal(current, e)
	}
	timeline, e := ev.ListForFinding(ctx, f.ID)
	if e != nil || len(timeline) != 3 {
		t.Fatal(timeline, e)
	}
}
func TestSourceFindingApprovalRetainsSeparateWriteOnRejectedTransition(t *testing.T) {
	s, r, _, user := findingWorkflowFixture(t)
	ctx := context.Background()
	f, _, e := r.Upsert(ctx, sample("partial"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Waive(ctx, user, f.ID, nil); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Approve(ctx, user, f.ID, "reject", nil); e == nil {
		t.Fatal("illegal transition allowed")
	}
	got, e := r.GetFull(ctx, f.ID)
	if e != nil || got.Status != findingmodel.StatusWaived || got.ApprovalDecision == nil || *got.ApprovalDecision != "rejected" || got.RequiresHumanApproval {
		t.Fatal(got, e)
	}
}
