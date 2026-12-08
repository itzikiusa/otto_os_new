package productrepo

import (
	"context"
	"encoding/hex"
	"fmt"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestSourceCreateTranscriptGetListRoundTrip(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	v, e := r.CreateTranscript(ctx, NewTranscript{StoryID: "s", Title: "Brainstorm Session 1", Body: "# Ideas\n- Idea A\n- Idea B", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	if v.StoryID != "s" {
		t.Fatal(v)
	}
	if v.Title != "Brainstorm Session 1" {
		t.Fatal(v)
	}
	if v.Body != "# Ideas\n- Idea A\n- Idea B" {
		t.Fatal(v)
	}
	if v.CreatedBy != "u" {
		t.Fatal(v)
	}
	got, e := r.GetTranscript(ctx, v.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got.ID != v.ID {
		t.Fatal(got)
	}
	if got.Title != v.Title {
		t.Fatal(got)
	}
	list, e := r.ListTranscripts(ctx, "s")
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 {
		t.Fatal(list)
	}
	if list[0].ID != v.ID {
		t.Fatal(list)
	}
}
func TestSourceDeleteTranscriptRemovesOnlyTarget(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a, e := r.CreateTranscript(ctx, NewTranscript{StoryID: "s", Title: "First", Body: "content 1", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	b, e := r.CreateTranscript(ctx, NewTranscript{StoryID: "s", Title: "Second", Body: "content 2", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.DeleteTranscript(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetTranscript(ctx, a.ID); e == nil {
		t.Fatal("target retained")
	}
	if _, e = r.GetTranscript(ctx, b.ID); e != nil {
		t.Fatal(e)
	}
	list, e := r.ListTranscripts(ctx, "s")
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 {
		t.Fatal(list)
	}
	if list[0].ID != b.ID {
		t.Fatal(list)
	}
}
func TestTranscriptKeysetTieStabilityAndBoundedUnicodeLiteralSearch(t *testing.T) {
	db, r := productFixture(t)
	ctx := context.Background()
	for i := 0; i < 105; i++ {
		body := "unmatched"
		if i == 0 {
			body = "First CAFÉ.[x] then café.[x], plus unrelated caféx."
		}
		_, e := db.Writer.Exec(`INSERT INTO product_transcripts(id,story_id,title,body,created_by,created_at) VALUES(?, 's', '', ?, 'u','2026-10-01T00:00:00Z')`, fmt.Sprintf("%03d", i), body)
		if e != nil {
			t.Fatal(e)
		}
	}
	first, e := r.TranscriptSummaries(ctx, "s", 3, nil)
	if e != nil || len(first.Items) != 3 || first.NextCursor == nil {
		t.Fatal(first, e)
	}
	if first.Items[0].ID != "104" || first.Items[0].BodyBytes != 9 {
		t.Fatal(first)
	}
	if _, e = r.CreateTranscript(ctx, NewTranscript{StoryID: "s", Title: "new", Body: "new", CreatedBy: "u"}); e != nil {
		t.Fatal(e)
	}
	next, e := r.TranscriptSummaries(ctx, "s", 3, first.NextCursor)
	if e != nil || next.Items[0].ID != "101" {
		t.Fatal(next, e)
	}
	var cursor *string
	found := []ProductTranscriptMatch{}
	pages := 0
	for {
		p, e := r.SearchTranscripts(ctx, "s", "café.[x]", 7, 5000, cursor)
		if e != nil {
			t.Fatal(e)
		}
		if len(p.Items) > 7 {
			t.Fatal(p)
		}
		found = append(found, p.Items...)
		pages++
		if p.NextCursor == nil {
			break
		}
		cursor = p.NextCursor
		if pages > 120 {
			t.Fatal("no progress")
		}
	}
	if len(found) != 1 || found[0].ID != "000" || found[0].MatchCount != 2 {
		t.Fatal(found)
	}
	if pages < 15 {
		t.Fatal("not scan-page bounded", pages)
	}
	owner, e := r.TranscriptStoryID(ctx, "000")
	if e != nil || owner != "s" {
		t.Fatal(owner, e)
	}
	for _, bad := range []string{"not-a-cursor", strings.Repeat("f", 2049), hex.EncodeToString([]byte(`["bad","id"]`)), hex.EncodeToString([]byte(`["2026-10-01T00:00:00Z",""]`)), hex.EncodeToString([]byte(`["2026-10-01T00:00:00Z","id","extra"]`))} {
		if _, e = r.TranscriptSummaries(ctx, "s", 1, &bad); e == nil {
			t.Fatal("bad cursor accepted", bad)
		}
	}
	for _, query := range []string{"", strings.Repeat("é", 4097)} {
		if _, e = r.SearchTranscripts(ctx, "s", query, 1, 1, nil); e == nil {
			t.Fatal("bad query accepted")
		}
	}
	raw, _ := orderedjson.Marshal([]string{"2026-10-01T00:00:00Z", "001"})
	upper := strings.ToUpper(hex.EncodeToString(raw))
	p, e := r.TranscriptSummaries(ctx, "s", 0, &upper)
	if e != nil || len(p.Items) != 1 || p.Items[0].ID != "000" {
		t.Fatal(p, e)
	}
}
func TestTranscriptSearchCapsMatchCountAndUsesUntitledFallback(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, e := r.CreateTranscript(ctx, NewTranscript{StoryID: "s", Body: "xx xx xx"}); e != nil {
			t.Fatal(e)
		}
	}
	p, e := r.SearchTranscripts(ctx, "s", "xx", 100, 2, nil)
	if e != nil || len(p.Items) != 1 || p.Items[0].MatchCount != 2 || p.NextCursor == nil {
		t.Fatal(p, e)
	}
	u, e := r.SearchTranscripts(ctx, "s", "untitled transcript", 100, 5000, nil)
	if e != nil || len(u.Items) != 2 {
		t.Fatal(u, e)
	}
	for _, s := range []string{"İ", "ΟΣ"} {
		v, e := r.CreateTranscript(ctx, NewTranscript{StoryID: s, Body: s})
		if e != nil {
			t.Fatal(e)
		}
		needle := "i̇"
		if s == "ΟΣ" {
			needle = "ος"
		}
		p, e := r.SearchTranscripts(ctx, s, needle, 1, 1, nil)
		if e != nil || len(p.Items) != 1 || p.Items[0].ID != v.ID {
			t.Fatal(p, e)
		}
	}
}
