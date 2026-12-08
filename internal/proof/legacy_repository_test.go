package proof

import (
	"context"
	"fmt"
	"otto/internal/findingmodel"
	"strings"
	"testing"
)

func TestSourceLegacyReviewCreateListAndOptInPruning(t *testing.T) {
	s, _, _ := proofFixture(t)
	r := s.Repository()
	ctx := context.Background()
	first, err := r.CreateReviewExport(ctx, "rev1", "ws1", "markdown", "# Proof Pack\n...", `{"total":3}`, "u1")
	if err != nil || first.Format != "markdown" || !strings.Contains(first.Markdown, "Proof Pack") {
		t.Fatal(first, err)
	}
	list, err := r.ListReviewExports(ctx, "rev1")
	if err != nil || len(list) != 1 || list[0].ReviewID != "rev1" {
		t.Fatal(list, err)
	}
	lastID := ""
	for i := 0; i < 7; i++ {
		var created findingmodel.ReviewProofPackExport
		if created, err = r.CreateReviewExport(ctx, "rev1", "ws1", "markdown", fmt.Sprintf("# %d", i), "{}", "u1"); err != nil {
			t.Fatal(err)
		}
		lastID = created.ID
	}
	if _, err = r.CreateReviewExport(ctx, "rev2", "ws1", "markdown", "# other", "{}", "u1"); err != nil {
		t.Fatal(err)
	}
	list, err = r.ListReviewExports(ctx, "rev1")
	if err != nil || len(list) != 8 {
		t.Fatal("default must keep all snapshots", len(list), err)
	}
	count, err := r.PruneReviewExports(ctx, "rev1", 5)
	if err != nil || count != 3 {
		t.Fatal(count, err)
	}
	list, err = r.ListReviewExports(ctx, "rev1")
	if err != nil || len(list) != 5 {
		t.Fatal(len(list), err)
	}
	found := false
	for _, v := range list {
		found = found || v.ID == lastID
	}
	if !found {
		t.Fatal("newest export was pruned")
	}
	list, err = r.ListReviewExports(ctx, "rev2")
	if err != nil || len(list) != 1 {
		t.Fatal("cross review pruning", len(list), err)
	}
	count, err = r.PruneReviewExports(ctx, "rev1", 0)
	if err != nil || count != 4 {
		t.Fatal("source minimum keep1", count, err)
	}
}
