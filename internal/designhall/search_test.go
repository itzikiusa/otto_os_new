package designhall

import (
	"context"
	"testing"
)

func TestSourceFTSMatchQuotesTermsAndPrefixesLast(t *testing.T) {
	eq(t, FTSMatch("hero card"), str(`"hero" "card"*`))
	eq(t, FTSMatch("a: (x) -"), (*string)(nil))
	eq(t, FTSMatch("LOY-142"), str(`"loy" "142"*`))
}
func TestSearchWithoutFTSUsesRealLikeAndFilterListing(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	a := sourceArtifact("A", "w1")
	a.Title = "100% private"
	insert(t, s, a)
	b := sourceArtifact("B", "w2")
	b.Title = "100X private"
	insert(t, s, b)
	hits, e := s.Search(ctx, "100%", ArtifactFilter{})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(hits), 1)
	eq(t, hits[0].Artifact.ID, "A")
	eq(t, hits[0].Snippet, "")
	eq(t, hits[0].Score, float64(0))
	hits, e = s.Search(ctx, "a", ArtifactFilter{})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(hits), 2)
}
