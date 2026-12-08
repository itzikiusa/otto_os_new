package connectionsectionsrepo

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"sync"
	"testing"
)

func fixture(t *testing.T) (*Repo, *state.Store, string, string) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "sections.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	u, e := identity.New(s).Create(context.Background(), "private", "unused", "Private", true)
	if e != nil {
		t.Fatal(e)
	}
	w, e := workspaces.New(s).Create(context.Background(), "Private", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	return New(s), s, w.ID, u.ID
}
func mustSection(t *testing.T, v Section, e error) Section {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func create(t *testing.T, r *Repo, ws string, p *string, n, scope, u string) Section {
	t.Helper()
	v, e := r.Create(context.Background(), ws, p, n, scope, u)
	return mustSection(t, v, e)
}
func ptr(s string) *string { return &s }
func has(rows []Section, id string) bool {
	for _, s := range rows {
		if s.ID == id {
			return true
		}
	}
	return false
}

// Literal source create_list_reorder_rename_delete: all20 original assertion sites.
func TestSourceCreateListReorderRenameDelete(t *testing.T) {
	r, _, ws, u := fixture(t)
	ctx := context.Background()
	a := create(t, r, ws, nil, "Platform", "connections", u)
	b := create(t, r, ws, nil, "Staging", "connections", u)
	if a.Position != 0 {
		t.Fatal(a)
	}
	if b.Position != 1 {
		t.Fatal(b)
	}
	if a.ParentID != nil {
		t.Fatal(a)
	}
	if a.Scope != "connections" {
		t.Fatal(a)
	}
	aws := create(t, r, ws, &a.ID, "AWS", "connections", u)
	ams := create(t, r, ws, &a.ID, "AMS", "connections", u)
	if aws.ParentID == nil || *aws.ParentID != a.ID {
		t.Fatal(aws)
	}
	if aws.Position != 0 {
		t.Fatal(aws)
	}
	if ams.Position != 1 {
		t.Fatal(ams)
	}
	db := create(t, r, ws, nil, "Clusters", "db", u)
	if db.Scope != "db" {
		t.Fatal(db)
	}
	if db.Position != 0 {
		t.Fatal(db)
	}
	rows, e := r.ListForWS(ctx, ws, "db")
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	rows, e = r.ListAll(ctx)
	if e != nil || len(rows) != 5 {
		t.Fatal(rows, e)
	}
	rows, e = r.ListForWS(ctx, ws, "connections")
	if e != nil || len(rows) != 4 {
		t.Fatal(rows, e)
	}
	if e = r.Reorder(ctx, ws, []string{b.ID, a.ID}); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(ctx, b.ID)
	if e != nil || got.Position != 0 {
		t.Fatal(got, e)
	}
	moved, e := r.Reparent(ctx, ams.ID, &aws.ID)
	if e != nil || moved.ParentID == nil || *moved.ParentID != aws.ID {
		t.Fatal(moved, e)
	}
	moved, e = r.Reparent(ctx, ams.ID, nil)
	if e != nil || moved.ParentID != nil {
		t.Fatal(moved, e)
	}
	renamed, e := r.Rename(ctx, a.ID, "Prod")
	if e != nil || renamed.Name != "Prod" {
		t.Fatal(renamed, e)
	}
	if e = r.Delete(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	rows, e = r.ListForWS(ctx, ws, "connections")
	if e != nil {
		t.Fatal(e)
	}
	if has(rows, a.ID) {
		t.Fatal(rows)
	}
	if has(rows, aws.ID) {
		t.Fatal(rows)
	}
	if !has(rows, b.ID) {
		t.Fatal(rows)
	}
	if !has(rows, ams.ID) {
		t.Fatal(rows)
	}
}
func TestRepositoryCrossWorkspaceParentsCyclesAndReorderRollback(t *testing.T) {
	r, s, ws, u := fixture(t)
	ctx := context.Background()
	other, e := workspaces.New(s).Create(ctx, "Other", t.TempDir(), u)
	if e != nil {
		t.Fatal(e)
	}
	a := create(t, r, ws, nil, "A", "connections", u)
	b := create(t, r, other.ID, &a.ID, "B", "db", u)
	if _, e = r.Reparent(ctx, a.ID, &b.ID); e == nil {
		t.Fatal("cycle accepted")
	}
	if _, e = r.Reparent(ctx, a.ID, ptr("missing")); e == nil {
		t.Fatal("missing ancestor accepted")
	}
	if _, e = r.Reparent(ctx, "missing", nil); e == nil {
		t.Fatal("missing section accepted")
	}
	if e = r.Reorder(ctx, ws, []string{b.ID, a.ID, a.ID}); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(ctx, b.ID)
	if e != nil || got.Position != 0 {
		t.Fatal(got, e)
	}
	got, e = r.Get(ctx, a.ID)
	if e != nil || got.Position != 2 {
		t.Fatal(got, e)
	}
	if _, e = s.Writer.Exec(`CREATE TRIGGER private_reorder_abort BEFORE UPDATE OF position ON connection_sections WHEN NEW.position=1 BEGIN SELECT RAISE(ABORT,'private');END`); e != nil {
		t.Fatal(e)
	}
	if e = r.Reorder(ctx, ws, []string{a.ID, a.ID}); e == nil {
		t.Fatal("trigger did not abort")
	}
	got, e = r.Get(ctx, a.ID)
	if e != nil || got.Position != 2 {
		t.Fatal("partial reorder committed", got, e)
	}
}
func TestSourceOpposingMovesAndExistingCycles(t *testing.T) {
	r, _, ws, u := fixture(t)
	a := create(t, r, ws, nil, "A", "connections", u)
	b := create(t, r, ws, nil, "B", "connections", u)
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, pair := range [][2]string{{a.ID, b.ID}, {b.ID, a.ID}} {
		workers.Add(1)
		go func(p [2]string) {
			defer workers.Done()
			<-start
			_, e := r.Reparent(context.Background(), p[0], &p[1])
			results <- e
		}(pair)
	}
	close(start)
	workers.Wait()
	close(results)
	success := 0
	for e := range results {
		if e == nil {
			success++
		} else {
			var c core.Error
			if !errors.As(e, &c) || c.Kind != core.Invalid {
				t.Fatal(e)
			}
		}
	}
	if success != 1 {
		t.Fatal(success)
	}
	ctx := context.Background()
	aa, e := r.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bb, e := r.Get(ctx, b.ID)
	if e != nil {
		t.Fatal(e)
	}
	if aa.ParentID != nil && bb.ParentID != nil {
		t.Fatal("opposing parents committed", aa, bb)
	}
	c := create(t, r, ws, nil, "C", "connections", u)
	if _, e = r.Reparent(ctx, c.ID, &c.ID); e == nil {
		t.Fatal("self parent accepted")
	}
	if _, e = r.Reparent(ctx, c.ID, ptr("missing")); e == nil {
		t.Fatal("missing parent accepted")
	}
	if _, e = r.Reparent(ctx, "missing", nil); e == nil {
		t.Fatal("missing section accepted")
	}
	if _, e = r.store.Writer.Exec(`UPDATE connection_sections SET parent_id=CASE id WHEN ? THEN ? ELSE ? END WHERE id IN (?,?)`, a.ID, b.ID, a.ID, a.ID, b.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.Reparent(ctx, c.ID, &a.ID); e == nil {
		t.Fatal("persisted cyclic chain accepted")
	}
	repaired, e := r.Reparent(ctx, a.ID, nil)
	if e != nil || repaired.ParentID != nil {
		t.Fatal(repaired, e)
	}
	if _, e = r.Reparent(ctx, c.ID, &b.ID); e != nil {
		t.Fatal("repaired chain rejected", e)
	}
}
func TestSectionJSONStrictTimestampAndNullableParent(t *testing.T) {
	r, _, ws, u := fixture(t)
	v := create(t, r, ws, nil, "A", "connections", u)
	raw, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	var round Section
	if e = json.Unmarshal(raw, &round); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{`{}`, `{"id":1}`, `{"id":"x","workspace_id":"w","name":"n","position":0,"scope":"connections","created_by":"u","created_at":"bad"}`} {
		if e = json.Unmarshal([]byte(bad), &round); e == nil {
			t.Fatal("bad DTO accepted", bad)
		}
	}
	if round.ParentID != nil {
		t.Fatal(round)
	}
}

func TestRepositoryDeleteKeepsSourceTwoStatementFailureBoundary(t *testing.T) {
	r, s, ws, u := fixture(t)
	ctx := context.Background()
	section := create(t, r, ws, nil, "A", "connections", u)
	if _, e := s.Writer.Exec(`INSERT INTO connections(id,workspace_id,name,kind,params_json,section_id,created_by,created_at)VALUES('private-ref',?,'private','ssh','{}',?,?,'2026-01-01T00:00:00Z');CREATE TRIGGER private_section_delete_abort BEFORE DELETE ON connection_sections BEGIN SELECT RAISE(ABORT,'private');END`, ws, section.ID, u); e != nil {
		t.Fatal(e)
	}
	if e := r.Delete(ctx, section.ID); e == nil {
		t.Fatal("delete trigger did not fail")
	}
	var ref *string
	if e := s.Reader.QueryRow(`SELECT section_id FROM connections WHERE id='private-ref'`).Scan(&ref); e != nil || ref != nil {
		t.Fatal("source already-cleared reference was rolled back", ref, e)
	}
	if _, e := r.Get(ctx, section.ID); e != nil {
		t.Fatal("failed deletion removed section", e)
	}
}
func TestRepositoryMandatoryStorageTypesAndChronoPrecision(t *testing.T) {
	r, s, ws, u := fixture(t)
	v := create(t, r, ws, nil, "A", "connections", u)
	ctx := context.Background()
	for _, update := range []string{`name=CAST(X'ff' AS TEXT)`, `name=X'41'`, `position=1.5`} {
		if _, e := s.Writer.Exec("UPDATE connection_sections SET "+update+" WHERE id=?", v.ID); e != nil {
			t.Fatal(e)
		}
		if _, e := r.Get(ctx, v.ID); e == nil {
			t.Fatal("mandatory source storage coercion", update)
		}
		if _, e := s.Writer.Exec(`UPDATE connection_sections SET name='A',position=0 WHERE id=?`, v.ID); e != nil {
			t.Fatal(e)
		}
	}
	const stamp = "2016-12-31T23:59:60.123456789+00:00"
	if _, e := s.Writer.Exec(`UPDATE connection_sections SET created_at=? WHERE id=?`, stamp, v.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(ctx, v.ID)
	if e != nil || got.CreatedAt.RFC3339() != stamp {
		t.Fatal(got, e)
	}
}
