package proof

import (
	"strings"
	"testing"
)

func TestSourceEvidenceStatusMappers(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  ArtifactStatus
	}{{"success", ArtifactPassed}, {"FAILURE", ArtifactFailed}, {"in_progress", ArtifactPending}, {"none", ArtifactInfo}, {"weird", ArtifactInfo}} {
		if got := CIArtifactStatus(tc.value); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	for _, tc := range []struct {
		value uint16
		want  ArtifactStatus
	}{{200, ArtifactPassed}, {204, ArtifactPassed}, {404, ArtifactFailed}, {500, ArtifactFailed}, {301, ArtifactInfo}, {0, ArtifactFailed}} {
		if got := HTTPEvidenceStatus(tc.value); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	if ReadEvidenceStatus(false) != ArtifactPassed || ReadEvidenceStatus(true) != ArtifactFailed {
		t.Fatal("read outcome misrepresented")
	}
}
func TestSourcePRConsistencyAndHonestThinDescription(t *testing.T) {
	good := PRConsistencyInput{Title: "Add proof snapshots", Description: "This adds immutable snapshots to the proof module. Testing: ran cargo test for otto-core.", FilesChanged: []string{"crates/otto-core/src/proof.rs"}, Additions: 120, Deletions: 4, HasPassingTests: true}
	g := CheckPRConsistency(good)
	if !g.Passed || g.HardFail || PRCheckArtifactStatus(g) != ArtifactPassed {
		t.Fatal(g)
	}
	liar := PRConsistencyInput{Title: "Fix the bug", Description: "Fixed it in proof.rs. All tests pass now and CI is green.", FilesChanged: []string{"crates/otto-core/src/proof.rs"}, Additions: 5, Deletions: 1, HasFailingTests: true}
	l := CheckPRConsistency(liar)
	if !l.HardFail || l.Passed || PRCheckArtifactStatus(l) != ArtifactFailed {
		t.Fatal(l)
	}
	thin := CheckPRConsistency(PRConsistencyInput{Title: "x", Description: "short", FilesChanged: []string{"crates/otto-keychain/src/lib.rs"}, Additions: 50})
	if thin.Passed || thin.HardFail || PRCheckArtifactStatus(thin) != ArtifactInfo {
		t.Fatal(thin)
	}
	unrelated := CheckPRConsistency(PRConsistencyInput{Title: "misc", Description: "Some unrelated prose that never names the files at all here.", FilesChanged: []string{"crates/otto-keychain/src/lib.rs"}, Additions: 50})
	found := false
	for _, check := range unrelated.Checks {
		if check.Key == "mentions_change" && !check.Passed {
			found = true
		}
	}
	if !found {
		t.Fatal("unmentioned change was ignored")
	}
}
func TestSourceStableBundleHashAndEscapedReports(t *testing.T) {
	a := map[string]any{"b": 1, "a": []any{1, 2, map[string]any{"y": 9, "x": 8}}}
	b := map[string]any{"a": []any{1, 2, map[string]any{"x": 8, "y": 9}}, "b": 1}
	ah, err := BundleSHA256(a)
	if err != nil {
		t.Fatal(err)
	}
	bh, err := BundleSHA256(b)
	if err != nil || ah != bh {
		t.Fatal("key-order dependent bundle hash", err)
	}
	c := map[string]any{"a": []any{1, 2, map[string]any{"x": 8, "y": 10}}, "b": 1}
	ch, err := BundleSHA256(c)
	if err != nil || ah == ch {
		t.Fatal("different evidence shares digest", err)
	}
	if ContentSHA256("hello") != ContentSHA256("hello") || ContentSHA256("hello") == ContentSHA256("world") {
		t.Fatal("content hash unstable")
	}
	pack := Pack{Title: "Stricter proof", WorkItemKind: WorkItemSession, Status: StatusPassed}
	arts := []Artifact{testArt(ArtifactCommand, "cargo test --workspace", ArtifactPassed, nil)}
	contract := ComputeDoneContract(pack, arts, DoneContractPolicy{})
	v := ReportView{Pack: pack, Artifacts: arts, Contract: contract, Badges: []string{"tests_passed"}, GeneratedAt: "2026-06-26T12:00:00Z"}
	md := RenderReportMD(v)
	if !strings.Contains(md, "# Proof Pack") || !strings.Contains(md, "Done contract") || !strings.Contains(md, "cargo test --workspace") {
		t.Fatal("report sections absent")
	}
	html := RenderReportHTML(v)
	if !strings.HasPrefix(html, "<!doctype html>") || !strings.Contains(html, "Done contract") {
		t.Fatal("html report incomplete")
	}
	manual := Pack{WorkItemKind: WorkItemManual, Summary: "<script>alert(1)</script>"}
	html = RenderReportHTML(ReportView{Pack: manual, Contract: ComputeDoneContract(manual, nil, DoneContractPolicy{}), GeneratedAt: "t"})
	if strings.Contains(html, "<script>") || !strings.Contains(html, "&lt;script&gt;") {
		t.Fatal("unescaped report content")
	}
}
