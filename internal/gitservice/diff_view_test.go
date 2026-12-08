package gitservice

import "testing"

func TestCappedProviderViewKeepsTotalsAndSourceFlags(t *testing.T) {
	source := DiffResponse{Files: []FileDiff{{Path: "a", Hunks: []Hunk{{Lines: []DiffLine{{Origin: "add", Content: "abc"}}}}}, {Path: "b", Hunks: []Hunk{{Lines: []DiffLine{{Origin: "del", Content: "old"}}}}}}}
	caps := DiffCaps{FileLines: 1, FileBytes: 10, TotalLines: 1, TotalBytes: 10}
	out := CappedDiffView(source, DiffOptions{Caps: &caps})
	if out.Truncated == nil || !*out.Truncated || len(out.Files[0].Hunks) != 1 || len(out.Files[1].Hunks) != 0 || out.TotalAdded == nil || *out.TotalAdded != 1 || *out.TotalDeleted != 1 {
		t.Fatalf("%+v", out)
	}
	out.Files[0].Hunks[0].Lines[0].Content = "changed by response consumer"
	if source.Files[0].Hunks[0].Lines[0].Content != "abc" {
		t.Fatal("capped response aliases immutable source hunks")
	}
	summary := CappedDiffView(source, DiffOptions{Summary: true})
	if len(summary.Files[0].Hunks) != 0 || summary.Files[0].HunksOmitted == nil || source.Files[0].Hunks == nil {
		t.Fatal("mutated source or missing summary flag")
	}
}
