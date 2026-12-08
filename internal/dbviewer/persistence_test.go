package dbviewer

import (
	"context"
	"encoding/json"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"testing"
)

func TestSavedAndWidgetListsApplyLiveConnectionAccess(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	ctx := context.Background()
	plain := mustValue(s.CreateSaved(ctx, NewSavedQuery{WorkspaceID: *c.WorkspaceID, Name: "plain", Statement: "SELECT 1", CreatedBy: "bob"}))
	linked := mustValue(s.CreateSaved(ctx, NewSavedQuery{WorkspaceID: *c.WorkspaceID, ConnectionID: &c.ID, Name: "linked", Statement: "GET key", CreatedBy: "bob"}))
	widget := mustValue(s.CreateWidget(ctx, NewWidget{WorkspaceID: *c.WorkspaceID, ConnectionID: c.ID, Title: "metric", Statement: "GET key", Viz: "stat", Mapping: json.RawMessage(`{}`), Options: json.RawMessage(`{}`), CreatedBy: "bob"}))
	if len(mustValue(s.ListSavedForUser(ctx, *c.WorkspaceID, "bob"))) != 2 || len(mustValue(s.ListWidgetsForUser(ctx, *c.WorkspaceID, "bob"))) != 1 {
		t.Fatal("legacy own list")
	}
	_ = storePolicy(t, s.pool, policyFor(c.ID, "alice", []string{"discover", "db_query"}, nil))
	visible := mustValue(s.ListSavedForUser(ctx, *c.WorkspaceID, "bob"))
	if len(visible) != 1 || visible[0].ID != plain.ID {
		t.Fatal("inaccessible linked saved query visible", visible)
	}
	if len(mustValue(s.ListWidgetsForUser(ctx, *c.WorkspaceID, "bob"))) != 0 {
		t.Fatal("inaccessible widget visible")
	}
	// Unfiltered/admin helpers and id lookups intentionally delegate; HTTP owns
	// workspace-role and record-owner admission, as in the source.
	if len(mustValue(s.ListSaved(ctx, *c.WorkspaceID))) != 2 || mustValue(s.GetSaved(ctx, linked.ID)).ID != linked.ID || mustValue(s.GetWidget(ctx, widget.ID)).ID != widget.ID {
		t.Fatal("source layering changed")
	}
	_, e := s.CreateSaved(ctx, NewSavedQuery{WorkspaceID: *c.WorkspaceID, ConnectionID: &c.ID, Name: "denied", CreatedBy: "bob"})
	assertErrorKind(t, e, core.NotFound, "")
}
func TestWidgetSaveUpdateAndRuntimeReadOnlyAndDashboardScope(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	ctx := context.Background()
	c := mustValue(s.connections.Get(ctx, id))
	input := NewWidget{WorkspaceID: *c.WorkspaceID, ConnectionID: id, Title: "metric", Statement: "SET key changed", Viz: "stat", Mapping: json.RawMessage(`{}`), Options: json.RawMessage(`{}`), CreatedBy: "alice"}
	_, e := s.CreateWidget(ctx, input)
	assertErrorKind(t, e, core.Invalid, "widgets must be read-only")
	input.Statement = "GET key"
	input.DashboardID = testPtr("missing")
	_, e = s.CreateWidget(ctx, input)
	assertErrorKind(t, e, core.Invalid, "does not exist in this workspace")
	dash := mustValue(s.CreateDashboard(ctx, "foreign", "foreign", "alice"))
	input.DashboardID = &dash.ID
	_, e = s.CreateWidget(ctx, input)
	assertErrorKind(t, e, core.Invalid, "does not exist in this workspace")
	input.DashboardID = nil
	widget := mustValue(s.CreateWidget(ctx, input))
	_, e = s.UpdateWidget(ctx, widget.ID, WidgetPatch{Statement: testPtr("DEL key")})
	assertErrorKind(t, e, core.Invalid, "widgets must be read-only")
	result := mustValue(s.RunWidget(ctx, widget.ID, "alice"))
	if result.Stats.RowCount != 1 {
		t.Fatal(result)
	}
	// Old persisted writes are rechecked at run time, not trusted from save time.
	_, e = s.repository.UpdateWidget(ctx, widget.ID, WidgetPatch{Statement: testPtr("DEL key")})
	mustOK(t, e)
	_, e = s.RunWidget(ctx, widget.ID, "alice")
	if e == nil {
		t.Fatal("legacy widget write executed")
	}
}
func TestHistoryFullEntryIsConnectionAndCurrentUserScoped(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	ctx := context.Background()
	mustOK(t, s.repository.AddHistory(ctx, c.ID, "alice", "GET key", true, 1, 1, nil))
	row := mustValue(s.repository.ListHistory(ctx, c.ID, 10))[0]
	_, e := s.GetHistory(ctx, c.ID, "bob", row.ID, false)
	assertNotFound(t, e)
	if got := mustValue(s.GetHistory(ctx, c.ID, "bob", row.ID, true)); got.Statement != "GET key" {
		t.Fatal(got)
	}
	_, e = s.GetHistory(ctx, "missing", "alice", row.ID, true)
	assertNotFound(t, e)
}

func TestListVisibleConnectionsReturnsWorkspaceAndGlobalAcrossCreators(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	ctx := context.Background()
	rootScoped := mustValue(s.connections.Create(ctx, connectionsrepo.NewConnection{
		WorkspaceID: c.WorkspaceID,
		Name:        "root-scoped",
		Kind:        connectionsrepo.Redis,
		Params:      json.RawMessage(`{"host":"fixture.invalid"}`),
		CreatedBy:   "root",
	}))
	rootGlobal := mustValue(s.connections.Create(ctx, connectionsrepo.NewConnection{
		WorkspaceID: nil,
		Name:        "root-global",
		Kind:        connectionsrepo.Redis,
		Params:      json.RawMessage(`{"host":"fixture.invalid"}`),
		CreatedBy:   "root",
	}))
	_, e := s.pool.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('other','other','/other','2026-01-01T00:00:00Z')`)
	mustOK(t, e)
	otherScoped := mustValue(s.connections.Create(ctx, connectionsrepo.NewConnection{
		WorkspaceID: testPtr("other"),
		Name:        "other-scoped",
		Kind:        connectionsrepo.Redis,
		Params:      json.RawMessage(`{"host":"fixture.invalid"}`),
		CreatedBy:   "root",
	}))

	got := mustValue(s.ListVisibleConnections(ctx, *c.WorkspaceID))
	ids := map[string]bool{}
	for i := range got {
		ids[got[i].ID] = true
	}
	if !ids[c.ID] || !ids[rootScoped.ID] || !ids[rootGlobal.ID] || ids[otherScoped.ID] || len(got) != 3 {
		t.Fatalf("unexpected visible connections for workspace %s: %+v", *c.WorkspaceID, got)
	}
}
