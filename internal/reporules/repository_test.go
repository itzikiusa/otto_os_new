package reporules

import (
	"context"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestSourceCreateListEnableDelete(t *testing.T) {
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = store.Writer.ExecContext(ctx, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','rules','/private','now')`); err != nil {
		t.Fatal(err)
	}
	r := New(store)
	first, err := r.Create(ctx, "ws", "u", NewRule{Title: "Use parameters", Body: "Bind SQL values"})
	if err != nil || !first.Enabled || first.CreatedBy != "u" {
		t.Fatal(first, err)
	}
	list, err := r.List(ctx, "ws")
	if err != nil || len(list) != 1 || list[0].ID != first.ID {
		t.Fatal(list, err)
	}
	disabled, err := r.SetEnabled(ctx, first.ID, false)
	if err != nil || disabled.Enabled {
		t.Fatal(disabled, err)
	}
	enabled, err := r.ListEnabled(ctx, "ws")
	if err != nil || len(enabled) != 0 {
		t.Fatal(enabled, err)
	}
	list, err = r.List(ctx, "ws")
	if err != nil || len(list) != 1 {
		t.Fatal("disabled rules omitted from all", list, err)
	}
	_, err = r.SetEnabled(ctx, first.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err = r.ListEnabled(ctx, "ws")
	if err != nil || len(enabled) != 1 {
		t.Fatal(enabled, err)
	}
	other, err := r.List(ctx, "other")
	if err != nil || len(other) != 0 {
		t.Fatal("workspace isolation", other, err)
	}
	if err = r.Delete(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	list, err = r.List(ctx, "ws")
	if err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}
