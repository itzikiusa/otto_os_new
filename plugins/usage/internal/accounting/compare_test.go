package accounting

import (
	"reflect"
	"testing"
)

func TestCompareKeepsDateOrderProviderAndUntrackedModels(t *testing.T) {
	ours := []OurCell{
		{Day: "2026-10-03", Provider: "gemini", Model: "shared", Totals: Totals{Total: 40, Input: 40, Cost: 2}},
		{Day: "2026-10-02", Provider: "codex", Model: "shared", Totals: Totals{Total: 20, Output: 20, Cost: 1}},
		{Day: "2026-10-03", Provider: "claude", Model: "other", Totals: Totals{Total: 10, Read: 10}},
	}
	theirs := []TheirCell{
		{Day: "2026-10-02", Model: "shared", Totals: Totals{Total: 50, Write: 50, Cost: 4}},
		{Day: "2026-10-02", Model: "claude-opus", Totals: Totals{Total: 10}},
		{Day: "2026-10-04", Model: "(unknown)", Totals: Totals{Total: 4}},
	}
	got := Compare(ours, theirs)
	wantRows := []Row{
		{Provider: "gemini", Model: "shared", Ours: Totals{Total: 60, Input: 40, Output: 20, Cost: 3}, Theirs: Totals{Total: 50, Write: 50, Cost: 4}},
		{Provider: "claude", Model: "claude-opus", Theirs: Totals{Total: 10}},
		{Provider: "claude", Model: "other", Ours: Totals{Total: 10, Read: 10}},
		{Provider: "untracked", Model: "(unknown)", Theirs: Totals{Total: 4}},
	}
	wantDays := []Day{
		{Day: "2026-10-02", Ours: Totals{Total: 20, Output: 20, Cost: 1}, Theirs: Totals{Total: 60, Write: 50, Cost: 4}},
		{Day: "2026-10-03", Ours: Totals{Total: 50, Input: 40, Read: 10, Cost: 2}},
		{Day: "2026-10-04", Theirs: Totals{Total: 4}},
	}
	if !reflect.DeepEqual(got.Rows, wantRows) || !reflect.DeepEqual(got.Daily, wantDays) {
		t.Fatalf("comparison rows = %#v, days = %#v", got.Rows, got.Daily)
	}
	if got.Ours != (Totals{Total: 70, Input: 40, Output: 20, Read: 10, Cost: 3}) ||
		got.Theirs != (Totals{Total: 64, Write: 50, Cost: 4}) {
		t.Fatalf("comparison totals = %#v / %#v", got.Ours, got.Theirs)
	}
}

func TestEmptyComparisonUsesEmptyLists(t *testing.T) {
	got := Compare(nil, nil)
	if got.Rows == nil || got.Daily == nil || len(got.Rows)+len(got.Daily) != 0 {
		t.Fatalf("empty comparison = %#v", got)
	}
}

func TestProviderInferenceMatchesUnicodeCaseFolding(t *testing.T) {
	got := Compare(nil, []TheirCell{{Day: "2026-10-02", Model: "HAİKU"}})
	if got.Rows[0].Provider != "untracked" {
		t.Fatalf("provider = %s, want untracked", got.Rows[0].Provider)
	}
}
