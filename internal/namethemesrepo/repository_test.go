package namethemesrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func fixture(t *testing.T) (*NameThemesRepo, *state.Store, string, string) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "themes.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	u, e := identity.New(s).Create(context.Background(), "one", "fixture", "One", false)
	if e != nil {
		t.Fatal(e)
	}
	v, e := identity.New(s).Create(context.Background(), "two", "fixture", "Two", true)
	if e != nil {
		t.Fatal(e)
	}
	return New(s), s, u.ID, v.ID
}
func exec(t *testing.T, s *state.Store, q string, args ...any) {
	t.Helper()
	if e := s.WithWrite(context.Background(), func(tx *sql.Tx) error { _, e := tx.Exec(q, args...); return e }); e != nil {
		t.Fatal(e)
	}
}
func assertNotFound(t *testing.T, e error, detail string) {
	t.Helper()
	var c core.Error
	if !errors.As(e, &c) || c.Kind != core.NotFound || c.Detail != detail {
		t.Fatalf("want NotFound %q got %v", detail, e)
	}
}
func TestSourceCustomThemeCRUD(t *testing.T) {
	r, _, u, v := fixture(t)
	ctx := context.Background()
	a, e := r.Create(ctx, u, "Family", []string{"Dad", "Mom"})
	if e != nil || a.Label != "Family" || !reflect.DeepEqual(a.Names, []string{"Dad", "Mom"}) {
		t.Fatal(a, e)
	}
	list, e := r.ListForOwner(ctx, u)
	if e != nil || len(list) != 1 {
		t.Fatal(list, e)
	}
	b, e := r.Update(ctx, a.ID, u, "Family", []string{"Dad", "Mom", "Sis"})
	if e != nil || len(b.Names) != 3 {
		t.Fatal(b, e)
	}
	_, e = r.Update(ctx, a.ID, v, "stolen", nil)
	assertNotFound(t, e, "name theme "+a.ID)
	assertNotFound(t, r.Delete(ctx, a.ID, v), "name theme "+a.ID)
	if e = r.Delete(ctx, a.ID, u); e != nil {
		t.Fatal(e)
	}
	list, e = r.ListForOwner(ctx, u)
	if e != nil || list == nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	_, e = r.Get(ctx, a.ID)
	assertNotFound(t, e, "get name theme")
}
func TestSourceActiveThemeUpsertUnvalidated(t *testing.T) {
	r, _, u, _ := fixture(t)
	ctx := context.Background()
	v, e := r.Active(ctx, u)
	if e != nil || v != nil {
		t.Fatal(v, e)
	}
	for _, id := range []string{"footballers", "none", " arbitrary non-owned stale id "} {
		if e = r.SetActive(ctx, u, id); e != nil {
			t.Fatal(e)
		}
		v, e = r.Active(ctx, u)
		if e != nil || v == nil || *v != id {
			t.Fatal(v, e)
		}
	}
}
func TestVerbatimNamesOrderingAndCorruptRows(t *testing.T) {
	r, s, u, v := fixture(t)
	ctx := context.Background()
	want := []string{"", " Mom ", "Dad", "Dad", "\u0085", "\x00"}
	a, e := r.Create(ctx, u, " raw ", want)
	if e != nil || a.Label != " raw " || !reflect.DeepEqual(a.Names, want) {
		t.Fatal(a, e)
	}
	b, e := r.Create(ctx, u, "second", nil)
	if e != nil || b.Names == nil || len(b.Names) != 0 {
		t.Fatal(b, e)
	}
	_, e = r.Create(ctx, v, "other", []string{"other"})
	if e != nil {
		t.Fatal(e)
	}
	exec(t, s, `UPDATE name_themes SET created_at='2000-01-01T00:00:00+00:00' WHERE id=?`, a.ID)
	list, e := r.ListForOwner(ctx, u)
	if e != nil || len(list) != 2 || list[0].ID != b.ID || list[1].ID != a.ID {
		t.Fatal(list, e)
	}
	for _, bad := range []string{`null`, `[null]`, `[1]`, `["\ud800"]`, `{}`, `["ok"] garbage`, `[], "ignored": 1`} {
		exec(t, s, `UPDATE name_themes SET names_json=? WHERE id=?`, bad, a.ID)
		got, e := r.Get(ctx, a.ID)
		if e != nil || got.Names == nil || len(got.Names) != 0 {
			t.Fatalf("bad=%q got=%#v err=%v", bad, got, e)
		}
	}
	exec(t, s, `UPDATE name_themes SET created_at='2016-12-31T23:59:60.123400+00:00' WHERE id=?`, a.ID)
	a, e = r.Get(ctx, a.ID)
	if e != nil || !a.CreatedAt.LeapSecond() {
		t.Fatal(a, e)
	}
	raw, e := json.Marshal(a)
	if e != nil || !strings.Contains(string(raw), `2016-12-31T23:59:60.123400Z`) {
		t.Fatal(string(raw), e)
	}
	exec(t, s, `UPDATE name_themes SET created_at='broken' WHERE id=?`, a.ID)
	_, e = r.ListForOwner(ctx, u)
	if e == nil || !strings.Contains(e.Error(), "bad timestamp 'broken'") {
		t.Fatal(e)
	}
}
func TestModelSourceSerde(t *testing.T) {
	var a CustomTheme
	if e := json.Unmarshal([]byte(`["id","owner","label",["n"],"2016-12-31T23:59:60Z"]`), &a); e != nil || a.ID != "id" || !a.CreatedAt.LeapSecond() {
		t.Fatal(a, e)
	}
	for _, bad := range []string{`{"id":"x","id":"y","owner_id":"o","label":"l","names":[],"created_at":"2000-01-01T00:00:00Z"}`, `["id","o","l",null,"2000-01-01T00:00:00Z"]`, `["id","o","l",["\ud800"],"2000-01-01T00:00:00Z"]`} {
		if e := json.Unmarshal([]byte(bad), &a); e == nil {
			t.Fatal("accepted", bad)
		}
	}
}
