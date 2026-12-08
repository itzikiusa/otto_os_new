package handover

import (
	"context"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"testing"
)

func TestNewAgentUsesSourceCWDTrimmedProviderAndDefaultOrReviewedTitle(t *testing.T) {
	s, m, u := fixture(t, nil)
	seen := 0
	s.options.Create = func(_ context.Context, actor identity.User, source sessionmodel.Session, provider, title string) (sessionmodel.Session, error) {
		seen++
		if actor.ID != u.ID || source.ID != "source" || provider != "codex" || title != "Handover from claude" {
			t.Fatal(actor, source, provider, title)
		}
		row := sessionmodel.Session{ID: "new", WorkspaceID: source.WorkspaceID, Kind: sessionmodel.Agent, Provider: provider, Title: title, CWD: source.CWD, CreatedBy: actor.ID}
		m.mu.Lock()
		m.rows[row.ID] = row
		m.mu.Unlock()
		return row, nil
	}
	brief := "reviewed"
	row, e := s.Begin(context.Background(), u, "source", Request{Target: Target{Kind: "new_agent", Provider: " codex "}, Brief: &brief})
	if e != nil || seen != 1 || row.ID != "new" {
		t.Fatal(row, e, seen)
	}
	s.Close()
}

func TestAcknowledgementCannotArchiveForeignSourceOrChangedWorkspace(t *testing.T) {
	s, m, u := fixture(t, nil)
	ctx := context.Background()
	d := Delivery{ID: "saved", SourceID: "source", State: "sent", Brief: "b", ArchiveSource: true}
	if _, e := s.save(ctx, "target", &d, "sent", nil); e != nil {
		t.Fatal(e)
	}
	m.mu.Lock()
	row := m.rows["source"]
	row.CreatedBy = "foreign"
	m.rows["source"] = row
	m.mu.Unlock()
	if _, e := s.Acknowledge(ctx, u, "target", d.ID); e == nil {
		t.Fatal("foreign source archived")
	}
	m.mu.Lock()
	row.CreatedBy = u.ID
	row.WorkspaceID = "changed"
	m.rows["source"] = row
	m.mu.Unlock()
	if _, e := s.Acknowledge(ctx, u, "target", d.ID); e == nil {
		t.Fatal("source workspace change ignored")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.archived) != 0 {
		t.Fatal(m.archived)
	}
}
