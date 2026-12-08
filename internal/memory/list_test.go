package memory

import (
	"context"
	"fmt"
	"testing"
)

func TestSourceMemoryListFiltersBeforeLimitAndActiveHashLookup(t *testing.T) {
	s, db := memoryFixture(t)
	ctx := context.Background()
	story := "user:alice"
	otherStory := "user:bob"
	var mine Memory
	for i := 0; i < 105; i++ {
		in := DefaultNewMemory()
		in.Collection = "assistant"
		in.Scope = Story
		in.StoryID = &story
		in.Kind = "fact"
		in.Title = fmt.Sprint(i)
		in.Body = fmt.Sprint("body ", i)
		in.Tags = []string{"keep"}
		by := "alice"
		if i%2 == 0 {
			in.Visibility = "private"
			by = "bob"
		}
		if i == 1 {
			in.StoryID = &otherStory
		}
		if i == 3 {
			in.Collection = "other"
		}
		if i == 5 {
			in.Kind = "decision"
		}
		if i == 7 {
			in.Tags = []string{"skip"}
		}
		rows, err := s.Save(ctx, "ws", by, []NewMemory{in})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Writer.Exec(`UPDATE memories SET updated_at=? WHERE id=?`, fmt.Sprintf("2026-10-01T00:%02d:%02dZ", i/60, i%60), rows[0].ID); err != nil {
			t.Fatal(err)
		}
		if i == 103 {
			mine = rows[0]
		}
	}
	rows, err := s.List(ctx, "ws", ListFilter{})
	if err != nil || len(rows) != 100 {
		t.Fatal(len(rows), err)
	}
	collection, kind, tag := "assistant", "fact", "keep"
	viewer := "alice"
	rows, err = s.List(ctx, "ws", ListFilter{Collection: &collection, Kind: &kind, StoryID: &story, Tag: &tag, Viewer: &viewer, Limit: 1})
	if err != nil || len(rows) != 1 || rows[0].ID != mine.ID {
		t.Fatal(rows, err)
	}
	found, err := s.FindByHash(ctx, "ws", "assistant", Story, &story, ContentHash(mine.Body))
	if err != nil || found == nil || found.ID != mine.ID {
		t.Fatal(found, err)
	}
	if _, err := s.SoftForget(ctx, "ws", mine.ID); err != nil {
		t.Fatal(err)
	}
	found, err = s.FindByHash(ctx, "ws", "assistant", Story, &story, ContentHash(mine.Body))
	if err != nil || found != nil {
		t.Fatal("source find_by_hash returned forgotten row", found, err)
	}
	rows, err = s.List(ctx, "ws", ListFilter{IncludeInactive: true, Limit: 200})
	if err != nil || len(rows) != 105 {
		t.Fatal(len(rows), err)
	}
	rows, err = s.List(ctx, "other", ListFilter{})
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
