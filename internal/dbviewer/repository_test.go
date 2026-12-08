package dbviewer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/state"
	"otto/internal/state/testfixture"
)

var repositoryTemplate *testfixture.Pool

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "otto-dbviewer-test-")
	if err != nil {
		panic(err)
	}
	p, err := testfixture.New(context.Background(), dir)
	if err != nil {
		os.RemoveAll(dir)
		panic(err)
	}
	repositoryTemplate = p
	code := m.Run()
	if err := p.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}
func explorerFixture(t *testing.T) (*Repository, *state.Store) {
	t.Helper()
	s, _, err := repositoryTemplate.Clone(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return NewRepository(s), s
}
func testPtr[T any](v T) *T { return &v }
func mustValue[T any](v T, e error) T {
	if e != nil {
		panic(e)
	}
	return v
}
func mustOK(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func assertNotFound(t *testing.T, e error) {
	t.Helper()
	var c core.Error
	if !errors.As(e, &c) || c.Kind != core.NotFound {
		t.Fatalf("wanted not found, got %v", e)
	}
}

func TestRepositoryHistoryOwnershipUnicodePreviewAndFullStatement(t *testing.T) {
	r, s := explorerFixture(t)
	ctx := context.Background()
	big := strings.Repeat("אב🙂", 6000)
	for _, a := range []struct{ conn, user, sql string }{{"c", "alice", big}, {"c", "alice", "SELECT 1"}, {"c", "bob", "SELECT 2"}, {"other", "alice", "SELECT 3"}} {
		mustOK(t, r.AddHistory(ctx, a.conn, a.user, a.sql, true, 7, 1, nil))
	}
	_, e := s.Writer.Exec(`INSERT INTO db_query_history(id,connection_id,statement,ok,created_at,user_id)VALUES('legacy','c','old',0,'2000-01-01T00:00:00Z',NULL)`)
	mustOK(t, e)
	all := mustValue(r.ListHistory(ctx, "c", 100))
	if len(all) != 4 {
		t.Fatalf("all=%d", len(all))
	}
	own := mustValue(r.ListHistoryForUser(ctx, "c", "alice", 100))
	if len(own) != 2 {
		t.Fatalf("own=%d", len(own))
	}
	if v := mustValue(r.ListHistoryForUser(ctx, "c", "unknown", 100)); v == nil || len(v) != 0 {
		t.Fatalf("empty list=%#v", v)
	}
	for _, h := range own {
		raw := mustValue(json.Marshal(h))
		if h.Statement == "SELECT 1" {
			if h.StatementLen != nil || strings.Contains(string(raw), "statement_len") {
				t.Fatal("small statement length emitted")
			}
			continue
		}
		if utf8.RuneCountInString(h.Statement) != 16384 || !strings.HasPrefix(big, h.Statement) || h.StatementLen == nil || *h.StatementLen != 18000 {
			t.Fatalf("bad unicode preview %d/%v", utf8.RuneCountInString(h.Statement), h.StatementLen)
		}
		full := mustValue(r.GetHistory(ctx, h.ID))
		if full.Statement != big || full.StatementLen != nil {
			t.Fatal("full text changed or list marker retained")
		}
	}
	if one := mustValue(r.ListHistory(ctx, "c", 1)); len(one) != 1 {
		t.Fatal("limit")
	}
	if none := mustValue(r.ListHistory(ctx, "c", 0)); len(none) != 0 {
		t.Fatal("zero limit")
	}
	_, e = r.GetHistory(ctx, "absent")
	assertNotFound(t, e)
}

func TestRepositorySavedQueriesPrivateListsIndependentPatchAndMissingDeletes(t *testing.T) {
	r, _ := explorerFixture(t)
	ctx := context.Background()
	for _, a := range []struct{ ws, user string }{{"w", "alice"}, {"w", "bob"}, {"other", "alice"}} {
		_ = mustValue(r.CreateSaved(ctx, NewSavedQuery{WorkspaceID: a.ws, ConnectionID: testPtr("missing-connection"), Name: a.user, Statement: "SELECT 1", CreatedBy: a.user}))
	}
	own := mustValue(r.ListSavedForUser(ctx, "w", "alice"))
	if len(own) != 1 {
		t.Fatal(own)
	}
	all := mustValue(r.ListSaved(ctx, "w"))
	if len(all) != 2 {
		t.Fatal(all)
	}
	q := mustValue(r.UpdateSaved(ctx, own[0].ID, testPtr("renamed"), nil))
	if q.Name != "renamed" || q.Statement != "SELECT 1" {
		t.Fatal(q)
	}
	q = mustValue(r.UpdateSaved(ctx, q.ID, nil, testPtr("SELECT 2")))
	if q.Name != "renamed" || q.Statement != "SELECT 2" || q.ConnectionID == nil || *q.ConnectionID != "missing-connection" {
		t.Fatal(q)
	}
	// Repository preserves empty names and statements; HTTP/service validation is
	// a separate source layer, not an unsolicited persistence restriction.
	q = mustValue(r.UpdateSaved(ctx, q.ID, testPtr(""), testPtr("")))
	if q.Name != "" || q.Statement != "" {
		t.Fatal(q)
	}
	mustOK(t, r.DeleteSaved(ctx, q.ID))
	mustOK(t, r.DeleteSaved(ctx, q.ID))
	_, e := r.GetSaved(ctx, q.ID)
	assertNotFound(t, e)
	_, e = r.UpdateSaved(ctx, "absent", nil, nil)
	assertNotFound(t, e)
}

func TestRepositoryDashboardWidgetTriStateIsolationAndAtomicDelete(t *testing.T) {
	r, s := explorerFixture(t)
	ctx := context.Background()
	d := mustValue(r.CreateDashboard(ctx, "w", "z", "alice"))
	other := mustValue(r.CreateDashboard(ctx, "w", "a", "bob"))
	if string(d.Layout) != "[]" || d.RefreshSecs != nil || !d.CreatedAt.Equal(d.UpdatedAt) {
		t.Fatal("dashboard defaults", d)
	}
	if v := mustValue(r.DashboardWorkspace(ctx, d.ID)); v == nil || *v != "w" {
		t.Fatal(v)
	}
	if v := mustValue(r.DashboardWorkspace(ctx, "absent")); v != nil {
		t.Fatal(v)
	}
	newWidget := func(dash *string, user string) Widget {
		return mustValue(r.CreateWidget(ctx, NewWidget{WorkspaceID: "w", DashboardID: dash, ConnectionID: "missing-connection", Title: "counter", Statement: "SELECT 1", Viz: "table", Mapping: json.RawMessage(`{"n":9007199254740993}`), Options: json.RawMessage(`{}`), CreatedBy: user}))
	}
	filed := newWidget(&d.ID, "alice")
	keep := newWidget(&other.ID, "bob")
	unfiled := newWidget(nil, "alice")
	if !strings.Contains(string(filed.Mapping), "9007199254740993") {
		t.Fatal("JSON number rounded")
	}
	refresh := testPtr(int64(30))
	_ = mustValue(r.UpdateDashboard(ctx, d.ID, DashboardPatch{RefreshSecs: &refresh}))
	layout := json.RawMessage(`[{"widget_id":"fixture","x":1}]`)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, e := r.UpdateDashboard(ctx, d.ID, DashboardPatch{Name: testPtr("renamed")})
		errs <- e
	}()
	go func() {
		defer wg.Done()
		_, e := r.UpdateDashboard(ctx, d.ID, DashboardPatch{Layout: &layout})
		errs <- e
	}()
	wg.Wait()
	close(errs)
	for e := range errs {
		mustOK(t, e)
	}
	d = mustValue(r.GetDashboard(ctx, d.ID))
	if d.Name != "renamed" || string(d.Layout) != string(layout) || d.RefreshSecs == nil || *d.RefreshSecs != 30 {
		t.Fatal("independent patch lost fields", d)
	}
	var noRefresh *int64
	d = mustValue(r.UpdateDashboard(ctx, d.ID, DashboardPatch{RefreshSecs: &noRefresh}))
	if d.RefreshSecs != nil {
		t.Fatal("explicit null did not clear")
	}
	var noDashboard *string
	keep = mustValue(r.UpdateWidget(ctx, keep.ID, WidgetPatch{Title: testPtr("t2")}))
	keep = mustValue(r.UpdateWidget(ctx, keep.ID, WidgetPatch{DashboardID: &noDashboard}))
	if keep.Title != "t2" || keep.DashboardID != nil {
		t.Fatal(keep)
	}
	if v := mustValue(r.ListDashboards(ctx, "w")); len(v) != 2 || v[0].ID != other.ID {
		t.Fatal("dashboard name order", v)
	}
	if v := mustValue(r.ListWidgetsForUser(ctx, "w", "alice")); len(v) != 2 {
		t.Fatal(v)
	}
	if v := mustValue(r.ListDashboardsForUser(ctx, "w", "bob")); len(v) != 1 || v[0].ID != other.ID {
		t.Fatal(v)
	}
	// A second DELETE failing must roll back the first widget DELETE as well.
	_, e := s.Writer.Exec(fmt.Sprintf(`CREATE TRIGGER fixture_reject_dashboard_delete BEFORE DELETE ON db_dashboards WHEN OLD.id='%s' BEGIN SELECT RAISE(ABORT,'fixture refusal'); END`, d.ID))
	mustOK(t, e)
	if e = r.DeleteDashboard(ctx, d.ID); e == nil {
		t.Fatal("trigger failure swallowed")
	}
	_ = mustValue(r.GetWidget(ctx, filed.ID))
	_ = mustValue(r.GetDashboard(ctx, d.ID))
	_, e = s.Writer.Exec(`DROP TRIGGER fixture_reject_dashboard_delete`)
	mustOK(t, e)
	mustOK(t, r.DeleteDashboard(ctx, d.ID))
	_, e = r.GetWidget(ctx, filed.ID)
	assertNotFound(t, e)
	for _, id := range []string{keep.ID, unfiled.ID} {
		_ = mustValue(r.GetWidget(ctx, id))
	}
	mustOK(t, r.DeleteWidget(ctx, unfiled.ID))
	mustOK(t, r.DeleteWidget(ctx, unfiled.ID))
	_, e = r.UpdateWidget(ctx, "absent", WidgetPatch{})
	assertNotFound(t, e)
}

func TestRepositoryWidgetMoveAndConcurrentFieldsPreserveOtherValues(t *testing.T) {
	r, _ := explorerFixture(t)
	ctx := context.Background()
	d := mustValue(r.CreateDashboard(ctx, "w", "d", "alice"))
	w := mustValue(r.CreateWidget(ctx, NewWidget{WorkspaceID: "w", ConnectionID: "c", Title: "before", Statement: "SELECT 1", Viz: "table", Mapping: json.RawMessage(`{}`), Options: json.RawMessage(`{}`), CreatedBy: "alice"}))
	dashboard := &d.ID
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, e := r.UpdateWidget(ctx, w.ID, WidgetPatch{DashboardID: &dashboard})
		errs <- e
	}()
	go func() {
		defer wg.Done()
		_, e := r.UpdateWidget(ctx, w.ID, WidgetPatch{Statement: testPtr("SELECT 2"), Viz: testPtr("number")})
		errs <- e
	}()
	wg.Wait()
	close(errs)
	for e := range errs {
		mustOK(t, e)
	}
	w = mustValue(r.GetWidget(ctx, w.ID))
	if w.DashboardID == nil || *w.DashboardID != d.ID || w.Statement != "SELECT 2" || w.Viz != "number" || w.Title != "before" {
		t.Fatalf("lost independent fields: %+v", w)
	}
	if list := mustValue(r.ListWidgets(ctx, "w")); len(list) != 1 || list[0].ID != w.ID {
		t.Fatal(list)
	}
}

func TestRepositoryCorruptColumnsAreErrorsAndHistoryJSONHasNullableFields(t *testing.T) {
	r, s := explorerFixture(t)
	ctx := context.Background()
	d := mustValue(r.CreateDashboard(ctx, "w", "d", "alice"))
	_, e := s.Writer.Exec(`UPDATE db_dashboards SET layout_json='broken' WHERE id=?`, d.ID)
	mustOK(t, e)
	if _, e = r.GetDashboard(ctx, d.ID); e == nil {
		t.Fatal("malformed layout silently accepted")
	}
	_, e = s.Writer.Exec(`UPDATE db_dashboards SET layout_json='[]',created_at='broken' WHERE id=?`, d.ID)
	mustOK(t, e)
	if _, e = r.GetDashboard(ctx, d.ID); e == nil {
		t.Fatal("malformed time silently accepted")
	}
	mustOK(t, r.AddHistory(ctx, "c", "alice", "bad sql", false, 11, 0, testPtr("fixture upstream error")))
	h := mustValue(r.ListHistory(ctx, "c", 100))[0]
	raw := mustValue(json.Marshal(h))
	var wire map[string]any
	mustOK(t, json.Unmarshal(raw, &wire))
	if wire["ok"] != false || wire["duration_ms"] != float64(11) || wire["error"] != "fixture upstream error" || wire["user_id"] != "alice" {
		t.Fatal(string(raw))
	}
	_, e = s.Writer.Exec(`UPDATE db_query_history SET user_id=NULL,error=NULL WHERE id=?`, h.ID)
	mustOK(t, e)
	raw = mustValue(json.Marshal(mustValue(r.GetHistory(ctx, h.ID))))
	mustOK(t, json.Unmarshal(raw, &wire))
	if wire["user_id"] != nil || wire["error"] != nil {
		t.Fatal(string(raw))
	}
}

func TestRepositoryJSONMaterializesValuesBeforeStorageLikeSource(t *testing.T) {
	r, s := explorerFixture(t)
	ctx := context.Background()
	w := mustValue(r.CreateWidget(ctx, NewWidget{WorkspaceID: "w", ConnectionID: "c", Title: "w", Statement: "SELECT 1", Viz: "table", CreatedBy: "alice", Mapping: json.RawMessage(` {"x":1,"x":9007199254740993,"nested":{"field":"old","field":"latest"}} `), Options: json.RawMessage(`null`)}))
	var raw string
	mustOK(t, s.Reader.QueryRowContext(ctx, `SELECT mapping_json FROM db_widgets WHERE id=?`, w.ID).Scan(&raw))
	if strings.Count(raw, `"x"`) != 1 || strings.Count(raw, `"field"`) != 1 || !strings.Contains(raw, "9007199254740993") || strings.Contains(raw, "old") {
		t.Fatal("stored JSON did not materialize duplicate fields", raw)
	}
}
