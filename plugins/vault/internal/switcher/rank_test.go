package switcher

import (
	"fmt"
	"reflect"
	"testing"
)

func TestPreparedRankerNarrowsOnlyMatchingPrefixAndKeepsAliasPriority(t *testing.T) {
	candidates := []Candidate{
		{Path: "b.md", Title: "Beta", Search: []string{"Beta", "b.md", "A-β"}, Aliases: []string{"Alias"}, MtimeNS: 10},
		{Path: "a.md", Title: "Alpha", Search: []string{"Alpha", "a.md", "ab"}, Aliases: []string{"AB"}, MtimeNS: 20},
		{Path: "p.md", Title: "Pi", Search: []string{"π", "p.md", "prefix"}, Aliases: []string{"prefix"}},
	}
	prepared := Prepare(candidates)
	for _, query := range []string{"", "a", "ab", "abzz", "abzzz", "", "abzzzz", "aβ", "a", "b", "π", "πi", "π", ""} {
		fresh := Prepare(candidates)
		if got, want := prepared.Rank(query), fresh.Rank(query); !reflect.DeepEqual(got, want) {
			t.Fatalf("query %q changed across cached and fresh ranker: got %+v, want %+v", query, got, want)
		}
	}
}

func TestPreparedSnapshotCanBoundMetadataSeparatelyFromFrame(t *testing.T) {
	if !FitsSnapshot(make([]Candidate, maxSnapshotCandidates)) || FitsSnapshot(make([]Candidate, maxSnapshotCandidates+1)) {
		t.Fatal("candidate count limit changed")
	}
	if FitsSnapshot([]Candidate{{Search: make([]string, maxSnapshotSearchForms+1)}}) {
		t.Fatal("accepted too many index strings")
	}
}

func TestRankUsesAliasBoundaryAndPathTieBreak(t *testing.T) {
	candidates := []Candidate{
		{Path: "z.md", Title: "Z", Search: []string{"z.md", "z", "a/b"}, Aliases: []string{"A/B"}},
		{Path: "a.md", Title: "A", Search: []string{"a.md", "a", "a/b"}, Aliases: []string{"a/b"}},
		{Path: "b.md", Title: "AB", Search: []string{"b.md", "ab"}},
		{Path: "no-match.md", Title: "Other", Search: []string{"other"}},
	}
	got := Rank(candidates, "ab")
	if len(got) != 3 || got[0].Path != "a.md" || got[1].Path != "z.md" || got[2].Path != "b.md" {
		t.Fatalf("unexpected ranking: %+v", got)
	}
	if got[0].Alias == nil || *got[0].Alias != "a/b" || got[0].Score != float32(4.97) || got[2].Alias != nil {
		t.Fatalf("unexpected alias or fuzzy score: %+v", got)
	}
}

func TestRankRecencyAndCap(t *testing.T) {
	candidates := make([]Candidate, 200)
	for i := range candidates {
		candidates[i] = Candidate{Path: fmt.Sprintf("%03d.md", i), MtimeNS: int64(i / 10)}
	}
	got := Rank(candidates, "")
	if len(got) != 50 || got[0].Path != "190.md" || got[9].Path != "199.md" || got[10].Path != "180.md" || got[49].Path != "159.md" {
		t.Fatalf("unexpected recency ranking: %+v", got)
	}
}

func TestFuzzyScoreCountsUnicodeCharacters(t *testing.T) {
	got, matched := fuzzyScore([]rune("π"), "α-π")
	if !matched || got != float32(2.47) {
		t.Fatalf("non-ASCII file name score: %v, %v", got, matched)
	}
	if _, matched := fuzzyScore([]rune("π"), "Π"); matched {
		t.Fatal("the host folds Unicode first; rank only folds ASCII")
	}
}
