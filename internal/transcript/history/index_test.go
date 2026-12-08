package history

import (
	"context"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func indexFixture(t *testing.T) *IndexRepo {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return NewIndexRepo(s)
}
func ptr[T any](v T) *T { return &v }
func TestIndexUpsertPreservesVisibleMetadataAndClearsNullableFacts(t *testing.T) {
	r := indexFixture(t)
	ctx := context.Background()
	a := IndexRow{Path: "/private/synthetic/a.jsonl", Provider: "claude", ProviderSessionID: ptr("a"), CWD: ptr("/fixture"), Title: ptr("A"), FirstPrompt: ptr("first"), StartedAt: ptr("2026-01-01T00:00:00Z"), LastActiveAt: ptr("2026-01-02T00:00:00Z"), Mtime: 10, Size: 100, Turns: ptr(int64(3))}
	if e := r.Upsert(ctx, a); e != nil {
		t.Fatal(e)
	}
	b := a
	b.Path = "/private/synthetic/b.jsonl"
	b.Provider = "codex"
	b.ProviderSessionID = ptr("b")
	b.LastActiveAt = ptr("2026-01-03T00:00:00Z")
	r.Upsert(ctx, b)
	refresh := a
	refresh.Title = nil
	refresh.FirstPrompt = nil
	refresh.StartedAt = nil
	refresh.LastActiveAt = nil
	refresh.CWD = nil
	refresh.ProviderSessionID = nil
	refresh.Turns = nil
	refresh.Mtime = 11
	r.Upsert(ctx, refresh)
	got, e := r.Get(ctx, a.Path)
	if e != nil || got == nil || got.Title == nil || *got.Title != "A" || got.CWD != nil || got.ProviderSessionID != nil || got.Turns != nil || got.IndexedAt == "" {
		t.Fatalf("refresh %+v %v", got, e)
	}
	list, e := r.List(ctx)
	if e != nil || len(list) != 2 || list[0].Path != b.Path {
		t.Fatalf("list %+v %v", list, e)
	}
	before := "2026-01-03T00:00:00Z"
	page, e := r.ListPage(ctx, &before, 100)
	if e != nil || len(page) != 1 || page[0].Path != a.Path {
		t.Fatalf("before %+v %v", page, e)
	}
	stamps, e := r.Stamps(ctx)
	if e != nil || stamps[a.Path] != (Stamp{11, 100}) {
		t.Fatal(stamps, e)
	}
	found, e := r.ByProviderSessionIDs(ctx, []string{"b"})
	if e != nil || len(found) != 1 {
		t.Fatal(found, e)
	}
	n, e := r.Retain(ctx, map[string]bool{b.Path: true})
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	missing, e := r.Get(ctx, a.Path)
	if e != nil || missing != nil {
		t.Fatal(missing, e)
	}
}
func TestIndexLookupChunksDoNotLoseRows(t *testing.T) {
	r := indexFixture(t)
	ctx := context.Background()
	ids := []string{}
	for i := 0; i < 405; i++ {
		id := string(rune(0x100 + i))
		ids = append(ids, id)
		if e := r.Upsert(ctx, IndexRow{Path: "/fixture/" + id, Provider: "claude", ProviderSessionID: &id}); e != nil {
			t.Fatal(e)
		}
	}
	got, e := r.ByProviderSessionIDs(ctx, ids)
	if e != nil || len(got) != 405 {
		t.Fatal(len(got), e)
	}
	if empty, e := r.ByProviderSessionIDs(ctx, nil); e != nil || len(empty) != 0 {
		t.Fatal(empty, e)
	}
}
