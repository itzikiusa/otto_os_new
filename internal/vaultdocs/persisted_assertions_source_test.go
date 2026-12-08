package vaultdocs

import (
	"context"
	"encoding/json"
	"otto/internal/orderedjson"
	"slices"
	"sort"
	"strconv"
	"testing"
)

func TestSourceUnfinishedReturnsExactRowIDs(t *testing.T) {
	repo := testRepository(t)
	ctx := context.Background()
	for i, status := range []string{"running", "summarizing", "reviewing", "revising", "done", "done_with_findings", "error", "cancelled", "interrupted"} {
		if e := repo.Upsert(ctx, row("r"+strconv.Itoa(i+1), 1, "docs", status, "2026-07-12T10:00:00Z")); e != nil {
			t.Fatal(e)
		}
	}
	rows, e := repo.ListUnfinished(ctx)
	if e != nil {
		t.Fatal(e)
	}
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	sort.Strings(ids)
	if !slices.Equal(ids, []string{"r1", "r2", "r3", "r4"}) {
		t.Fatal(ids)
	}
}
func TestSourceRefineRunRoundTripPreservesKindAndNotePath(t *testing.T) {
	run := recoveryRun()
	run.Kind = "refine"
	run.NotePath = "docs/a.md"
	raw, e := orderedjson.Marshal(run)
	if e != nil {
		t.Fatal(e)
	}
	var back Run
	if e = json.Unmarshal(raw, &back); e != nil {
		t.Fatal(e)
	}
	if back.Kind != "refine" {
		t.Fatal(back.Kind)
	}
	if back.NotePath != "docs/a.md" {
		t.Fatal(back.NotePath)
	}
}
