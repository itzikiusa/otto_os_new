package designhall

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestReviewVariantAcceptFallbackRetainsSourceRecordOrder(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "Hero", []byte("<h1>base</h1>")).Artifact
	provenance, e := json.Marshal(map[string]string{"padding": strings.Repeat("x", MaxProvenanceBytes-len(`{"padding":""}`))})
	if e != nil || len(provenance) != MaxProvenanceBytes {
		t.Fatal(len(provenance), e)
	}
	v, e := s.CommitVariant(ctx, a, []byte("<h1>draft</h1>"), "fallback-run", 1, a.HeadVersionID, UserAuthor("u1"), "draft", provenance)
	if e != nil {
		t.Fatal(e)
	}
	out, e := s.AcceptVariant(ctx, a.ID, v.ID, UserAuthor("u1"), false)
	if e != nil {
		t.Fatal(e)
	}
	want := fmt.Sprintf(`{"accepted_variant":{"version_id":%q,"run_id":"fallback-run","k":1}}`, v.ID)
	if string(out.Saved.Version.Provenance) != want {
		t.Fatalf("source minimal fallback order differs\ngot %s\nwant%s", out.Saved.Version.Provenance, want)
	}
}
