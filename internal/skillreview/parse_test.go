package skillreview

import (
	"os"
	"otto/internal/skillmodel"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourcePartialSkillFindingsPreservedUntilCleanResultComplete(t *testing.T) {
	p := filepath.Join(t.TempDir(), "findings.json")
	write(t, p, "[")
	if _, ok := readSkillFindings(p); ok {
		t.Fatal("partial consumed")
	}
	if _, e := os.Stat(p); e != nil {
		t.Fatal(e)
	}
	write(t, p, "[]")
	v, ok := readSkillFindings(p)
	if !ok || len(v) != 0 {
		t.Fatal(v, ok)
	}
	if _, e := os.Stat(p); !os.IsNotExist(e) {
		t.Fatal("complete not removed", e)
	}
}
func TestSourceCleanSkillTranscriptIsCompleteVerdict(t *testing.T) {
	if v, ok := parseSkillFindings("[]"); !ok || len(v) != 0 {
		t.Fatal(v, ok)
	}
	if _, ok := parseSkillFindings("[broken]"); ok {
		t.Fatal("broken accepted")
	}
}
func TestSourceSkillReviewAttemptPathsUnique(t *testing.T) {
	dir := t.TempDir()
	if findingsPath(dir, "review", 1) == findingsPath(dir, "review", 1) {
		t.Fatal("attempt collision")
	}
}
func TestSourceIncompleteFixerOutputNotConsumedAsSuccess(t *testing.T) {
	p := filepath.Join(t.TempDir(), "fix.json")
	for _, text := range []string{"", "{", "{}"} {
		write(t, p, text)
		if _, ok := readFixNote(p); ok {
			t.Fatal(text)
		}
		if _, e := os.Stat(p); e != nil {
			t.Fatal(e)
		}
	}
	write(t, p, `{"applied":[],"skipped":[],"notes":"nothing needed"}`)
	note, ok := readFixNote(p)
	if !ok || !strings.Contains(note, "nothing needed") {
		t.Fatal(note, ok)
	}
}
func TestTypedReviewParsersDoNotAcceptPartialOrUntypedFindings(t *testing.T) {
	for _, raw := range []string{`[{}]`, `[{"title":"x"}]`, `[{"title":" ","evidence":"p"}]`, `[{"title":"x","evidence":null}]`, `[{"title":"x","evidence":"p","severity":1}]`, `[{"title":"x","title":"y","evidence":"p"}]`} {
		if _, ok := parseSkillFindings(raw); ok {
			t.Fatal(raw)
		}
	}
	v, ok := parseSkillFindings("prefix ```json\n" + `[{"severity":" odd ","title":"x] with bracket","evidence":"p"}]` + "\n``` suffix")
	if !ok || len(v) != 1 || v[0].Severity != "Medium" || v[0].Code != "" {
		t.Fatal(v, ok)
	}
	if _, ok = readFixNote(filepath.Join(t.TempDir(), "missing")); ok {
		t.Fatal("missing accepted")
	}
}
func TestSummaryScoreRoundingAndStableDedup(t *testing.T) {
	s, ok := parseSummary(`prefix {"average_score":4.2,"scorecard":[{"area":"a","score":2.5},{"area":"b","score":999}],"findings":[{}, {"title":"x"}],"patch_plan":["a"]} suffix`)
	if !ok || s.Scorecard[0].Score != 3 || s.Scorecard[1].Score != 5 || len(s.Findings) != 1 {
		t.Fatal(s, ok)
	}
	fs := []skillmodel.SkillFinding{{Severity: "Low", Code: "X", Title: "a"}, {Severity: "Critical", Code: "C", Title: "b"}, {Severity: "High", Code: "x", Title: "A"}, {Severity: "High", Code: "D", Title: "d"}}
	s2 := mergeSummary(skillmodel.SkillStaticReport{Verdict: "Ready", AverageScore: 5, Findings: fs}, nil)
	if len(s2.Findings) != 3 || s2.Findings[0].Code != "C" || s2.Findings[1].Code != "D" || s2.Findings[2].Severity != "Low" || len(s2.PatchPlan) != 2 {
		t.Fatalf("%+v", s2)
	}
}
func TestFindingDedupUsesRustFullUnicodeLowercase(t *testing.T) {
	fs := []skillmodel.SkillFinding{{Code: "X", Title: "İ"}, {Code: "X", Title: "i"}, {Code: "Y", Title: "ΟΣ"}, {Code: "Y", Title: "ος"}}
	got := dedupeFindings(fs)
	if len(got) != 3 || got[0].Title != "İ" || got[1].Title != "i" || got[2].Title != "ΟΣ" {
		t.Fatalf("source full lowercase dedup %#v", got)
	}
}
func TestSeverityNormalizationDoesNotCollapseTurkishDottedI(t *testing.T) {
	fs, ok := parseSkillFindings(`[{"severity":"HİGH","title":"x","evidence":"p"}]`)
	if !ok || len(fs) != 1 || fs[0].Severity != "Medium" {
		t.Fatal(fs, ok)
	}
}
