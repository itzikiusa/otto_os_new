package findingsrepo

import (
	"context"
	"otto/internal/events"
	"otto/internal/findingmodel"
	"testing"
)

func TestSourceFindingAuditFailureStillPublishesCommittedChange(t *testing.T) {
	s, r, ev, user := findingWorkflowFixture(t)
	ctx := context.Background()
	f, _, e := r.Upsert(ctx, sample("audit-fail"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.store.Writer.Exec(`CREATE TRIGGER fail_finding_audit BEFORE INSERT ON finding_events BEGIN SELECT RAISE(FAIL, 'audit unavailable'); END`); e != nil {
		t.Fatal(e)
	}
	sub := s.Bus.Subscribe()
	defer sub.Close()
	got, e := s.Accept(ctx, user, f.ID)
	if e != nil || got.Status != findingmodel.StatusAccepted {
		t.Fatal(got, e)
	}
	event, e := sub.TryRecv()
	update, ok := event.(events.FindingUpdated)
	if e != nil || !ok || update.FindingID != f.ID || update.Status != "accepted" {
		t.Fatal(event, e)
	}
	timeline, e := ev.ListForFinding(ctx, f.ID)
	if e != nil || len(timeline) != 0 {
		t.Fatal(timeline, e)
	}
}
func TestSourceFindingExplicitRuleStringsAndFalsePositive(t *testing.T) {
	s, r, _, user := findingWorkflowFixture(t)
	ctx := context.Background()
	f, _, e := r.Upsert(ctx, sample("explicit"))
	if e != nil {
		t.Fatal(e)
	}
	title, body, glob := "  Preserve me  ", " body ", "*.go"
	rule, e := s.ToRepoRule(ctx, user, f.ID, RepoRuleRequest{Title: &title, Body: &body, Glob: &glob})
	if e != nil || rule.Title != title || rule.Body != body || rule.Glob == nil || *rule.Glob != glob {
		t.Fatal(rule, e)
	}
	got, e := s.FalsePositive(ctx, user, f.ID, nil)
	if e != nil || got.Status != findingmodel.StatusFalsePositive {
		t.Fatal(got, e)
	}
}
