package memory

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestSourceMemorySearchBoundsNeedleAliasesAndPrivateFilters(t *testing.T) {
	s, _ := memoryFixture(t)
	ctx := context.Background()
	items := []NewMemory{}
	for i := 0; i < 205; i++ {
		in := DefaultNewMemory()
		in.Scope = Workspace
		in.Kind = "fact"
		in.Body = fmt.Sprint("Routine request logging metrics dashboards ", i)
		items = append(items, in)
	}
	if _, err := s.Save(ctx, "ws", "alice", items); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		k    uint64
		want int
	}{{0, 20}, {3, 3}, {200, 200}, {201, 200}, {^uint64(0), 200}} {
		hits, err := s.Search(ctx, "ws", MemoryQuery{K: tc.k})
		if err != nil || len(hits) != tc.want {
			t.Fatal(tc, len(hits), err)
		}
	}
	in := DefaultNewMemory()
	in.Scope = Workspace
	in.Kind = "constraint"
	in.Body = "Withdrawals over 2000 USD require manual compliance review and two-factor authentication."
	needle, err := s.Save(ctx, "ws", "alice", []NewMemory{in})
	if err != nil {
		t.Fatal(err)
	}
	text := "withdrawal manual compliance review"
	for _, mode := range []SearchMode{Hybrid, Semantic, Keyword} {
		hits, err := s.Search(ctx, "ws", MemoryQuery{Text: &text, K: 5, Mode: mode})
		if err != nil || len(hits) == 0 || len(hits) > 5 || hits[0].Memory.ID != needle[0].ID {
			t.Fatal(mode, hits, err)
		}
		if len(hits[0].Reasons) != 1 || hits[0].Reasons[0].Kind != "keyword" || hits[0].Reasons[0].Detail != `matched "withdrawal manual compliance review"` {
			t.Fatal(hits[0])
		}
	}
	in.Body = "alice private settlement"
	in.Visibility = "private"
	if _, err := s.Save(ctx, "ws", "alice", []NewMemory{in}); err != nil {
		t.Fatal(err)
	}
	in.Body = "shared settlement"
	in.Visibility = "shared"
	if _, err := s.Save(ctx, "ws", "alice", []NewMemory{in}); err != nil {
		t.Fatal(err)
	}
	text = "settlement"
	bob := "bob"
	hits, err := s.Search(ctx, "ws", MemoryQuery{Text: &text, Viewer: &bob})
	if err != nil || len(hits) != 1 || strings.Contains(hits[0].Memory.Body, "private") {
		t.Fatal(hits, err)
	}
	alice := "alice"
	hits, err = s.Search(ctx, "ws", MemoryQuery{Text: &text, Viewer: &alice})
	if err != nil || len(hits) != 2 {
		t.Fatal(hits, err)
	}
	s.Close()
}

func TestSourceMemoryRecallSixGroupsBudgetEscapingAndRefs(t *testing.T) {
	s, _ := memoryFixture(t)
	defer s.Close()
	ctx := context.Background()
	story := "story"
	kinds := []string{"constraint", "decision", "fact", "qa", "learning", "summary"}
	for _, kind := range kinds {
		in := DefaultNewMemory()
		in.Scope = Story
		in.StoryID = &story
		in.Kind = kind
		in.Body = kind + " `quoted`\nbody"
		in.Refs = []MemoryRef{{Kind: "manual", Ref: kind}}
		if _, err := s.Save(ctx, "ws", "u", []NewMemory{in}); err != nil {
			t.Fatal(err)
		}
	}
	brief, err := s.RecallBrief(ctx, "ws", story, RecallOpts{})
	if err != nil || brief.StoryID != story || len(brief.Sections) != 6 || len(brief.Used) != 6 || brief.TokenEstimate != 30 {
		t.Fatal(brief, err)
	}
	for i, sec := range brief.Sections {
		if !strings.Contains(sec.BodyMD, kinds[i]+" ʼquotedʼ body") || len(sec.Refs) != 1 || sec.Refs[0].Ref != kinds[i] {
			t.Fatal(sec)
		}
	}
	brief, err = s.RecallBrief(ctx, "ws", story, RecallOpts{TokenBudget: 5, Kinds: []string{"does-not-filter-source"}})
	if err != nil || len(brief.Sections) != 1 || brief.Sections[0].Heading != "Constraints & Requirements" || brief.TokenEstimate != 5 {
		t.Fatal(brief, err)
	}
}
