package producthttp

import (
	"context"
	"otto/internal/memory"
	"otto/internal/product"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func sourceProductArtifacts(t *testing.T) (*memory.Service, []memory.NewMemory) {
	t.Helper()
	f := privateFixture(t)
	mem, e := memory.New(f.store)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(mem.Close)
	answer := "USD only at launch; EUR is a fast-follow."
	q := productrepo.ProductQuestion{ID: "q1", StoryID: "s1", Text: "Which currencies are supported at launch?", Status: "answered", Answer: &answer, CreatedBy: "alice"}
	a := productrepo.ProductAnalysis{ID: "a1", StoryID: "s1", Status: "done", Summary: "- Decision: use webhooks instead of polling for settlement events\n- Constraint: withdrawals over 2000 USD require manual compliance review", CreatedBy: "alice"}
	items := []memory.NewMemory{}
	if m := product.MemoryFromAnsweredQuestion("s1", q); m != nil {
		items = append(items, *m)
	}
	items = append(items, product.MemoriesFromAnalysisSummary("s1", a)...)
	return mem, items
}

// Original otto-product/tests/memory_ingest.rs retains every assertion.
func TestSourceProductArtifactsBecomeSearchableMemories(t *testing.T) {
	t.Parallel()
	mem, items := sourceProductArtifacts(t)
	if len(items) < 3 {
		t.Fatal("expected qa + decision + constraint", items)
	}
	ctx := context.Background()
	if _, e := mem.Save(ctx, "ws", "alice", items); e != nil {
		t.Fatal(e)
	}
	story := "s1"
	query := "currencies supported launch"
	hits, e := mem.Search(ctx, "ws", memory.MemoryQuery{Text: &query, StoryID: &story, Mode: memory.Hybrid, K: 5})
	if e != nil {
		t.Fatal(e)
	}
	qa := false
	for _, h := range hits {
		qa = qa || strings.Contains(h.Memory.Body, "USD only")
	}
	if !qa {
		t.Fatal("qa not recalled", hits)
	}
	query = "webhooks settlement"
	hits, e = mem.Search(ctx, "ws", memory.MemoryQuery{Text: &query, StoryID: &story, Mode: memory.Hybrid, K: 5})
	if e != nil {
		t.Fatal(e)
	}
	decision := false
	for _, h := range hits {
		decision = decision || h.Memory.Kind == "decision"
	}
	if !decision {
		t.Fatal("decision not recalled", hits)
	}
}
func TestSourceProductRecallBriefGroupsStoryMemories(t *testing.T) {
	t.Parallel()
	mem, items := sourceProductArtifacts(t)
	ctx := context.Background()
	if _, e := mem.Save(ctx, "ws", "alice", items); e != nil {
		t.Fatal(e)
	}
	brief, e := mem.RecallBrief(ctx, "ws", "s1", memory.RecallOpts{TokenBudget: 1000, Kinds: []string{}})
	if e != nil {
		t.Fatal(e)
	}
	if len(brief.Sections) == 0 {
		t.Fatal("brief should have sections")
	}
	grouped := false
	for _, s := range brief.Sections {
		grouped = grouped || strings.Contains(s.Heading, "Constraints") || strings.Contains(s.Heading, "Decisions") || strings.Contains(s.Heading, "Answered")
	}
	if !grouped {
		t.Fatal("expected grouped headings", brief)
	}
	if brief.TokenEstimate > 1000 {
		t.Fatal(brief.TokenEstimate)
	}
}
