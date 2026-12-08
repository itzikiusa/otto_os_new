package skillevalcore

import (
	"fmt"
	"math"
	"os"
	"otto/internal/skillmodel"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceSanitizeMakesSafeNames(t *testing.T) {
	for in, want := range map[string]string{"golang-feature-implementation": "golang-feature-implementation", "a/b c.d": "a-b-c-d", "///": "skill"} {
		if got := SanitizeName(in); got != want {
			t.Fatal(got, want)
		}
	}
}
func TestSourceScoreSubtractsBySeverity(t *testing.T) {
	if pass, score := ScoreFindings(nil); !pass || score != 100 {
		t.Fatal(pass, score)
	}
	pass, score := ScoreFindings([]skillmodel.EvalFinding{{Severity: "fail", Issue: "x", Suggestion: "y"}, {Severity: "warn", Issue: "x", Suggestion: "y"}})
	if pass {
		t.Fatal("failed dimension passed")
	}
	if score != 67 {
		t.Fatal(score)
	}
}
func TestSourceInvalidOutputDistinctFromCleanVerdict(t *testing.T) {
	if f, ok := ParseFindings("[]"); !ok || len(f) != 0 {
		t.Fatal(f, ok)
	}
	for _, s := range []string{"", "not json", "[", `[{"issue":"unfinished`, `[{}]`, `[null]`, `{"error":"failed","details":[]}`} {
		if f, ok := ParseFindings(s); ok {
			t.Fatal("invalid output became clean verdict", s, f)
		}
	}
}
func TestSourceParseFindingsTolerant(t *testing.T) {
	f, ok := ParseFindings("ok:\n```json\n[{\"severity\":\"warn\",\"issue\":\"no ctx\",\"suggestion\":\"add ctx\",\"location\":\"a.go:3\"}]\n```")
	if !ok || len(f) != 1 {
		t.Fatal(f, ok)
	}
	if f[0].Issue != "no ctx" {
		t.Fatal(f)
	}
	if f[0].Suggestion != "add ctx" {
		t.Fatal(f)
	}
	f, ok = ParseFindings(`[{"body":"b","fix":"do x"}]`)
	if !ok || f[0].Issue != "b" {
		t.Fatal(f, ok)
	}
	if f[0].Suggestion != "do x" {
		t.Fatal(f)
	}
	if _, ok = ParseFindings("not json"); ok {
		t.Fatal("invalid")
	}
}
func TestSourceParseImprovementObject(t *testing.T) {
	v, ok := ParseImprovement("here:\n{\"base_iter\":1,\"skill\":\"---\\nname: x\\n---\\nbody\",\"summary\":\"tightened\"}")
	if !ok || v.BaseIter == nil || *v.BaseIter != 1 {
		t.Fatal(v, ok)
	}
	if !strings.Contains(v.Skill, "name: x") {
		t.Fatal(v)
	}
	if v.Summary != "tightened" {
		t.Fatal(v)
	}
}
func TestSourceDiffMarksChanges(t *testing.T) {
	d := SimpleDiff("a\nb\nc\n", "a\nB\nc\n")
	for _, s := range []string{"-b", "+B", " a", "@@"} {
		if !strings.Contains(d, s) {
			t.Fatal(d, s)
		}
	}
}
func TestSourceDiffTrimsCommonEndsAndCapsLCS(t *testing.T) {
	var old strings.Builder
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&old, "l%d\n", i)
	}
	d := SimpleDiff(old.String(), strings.Replace(old.String(), "l25\n", "L25\n", 1))
	if !strings.Contains(d, "-l25") || !strings.Contains(d, "+L25") {
		t.Fatal(d)
	}
	if !strings.Contains(d, "@@ -23,7 +23,7 @@") {
		t.Fatal(d)
	}
	var a, b strings.Builder
	for i := 0; i < 3000; i++ {
		fmt.Fprintf(&a, "a%d\n", i)
		fmt.Fprintf(&b, "b%d\n", i)
	}
	d = SimpleDiff(a.String(), b.String())
	del, add := 0, 0
	for _, l := range strings.Split(d, "\n") {
		if strings.HasPrefix(l, "-a") {
			del++
		}
		if strings.HasPrefix(l, "+b") {
			add++
		}
	}
	if del != 3000 {
		t.Fatal(del)
	}
	if add != 3000 {
		t.Fatal(add)
	}
	if SimpleDiff("same\n", "same\n") != "" {
		t.Fatal("same diff")
	}
}
func TestSourceBestIterPrefersHighScoreThenLatest(t *testing.T) {
	if got := BestIter([]HistoryEntry{{1, "x", 80}, {2, "y", 80}, {3, "z", 70}}); got != 2 {
		t.Fatal(got)
	}
}
func TestSourcePartialValidatorFilePreservedUntilCompleteVerdict(t *testing.T) {
	p := filepath.Join(t.TempDir(), "result.json")
	for _, s := range []string{"", "[", `[{"issue":"partial`} {
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
		if _, ok := ReadCaptureOutput(p, true); ok {
			t.Fatal("partial accepted")
		}
		raw, e := os.ReadFile(p)
		if e != nil || string(raw) != s {
			t.Fatal(string(raw), e)
		}
	}
	_ = os.WriteFile(p, []byte("[]"), 0600)
	if s, ok := ReadCaptureOutput(p, true); !ok || s != "[]" {
		t.Fatal(s, ok)
	}
	if _, e := os.Stat(p); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}
func TestSourceCleanTranscriptVerdictInvalidPassesDoNotScore(t *testing.T) {
	for _, s := range []string{"[]", "```json\n[]\n```", `{"findings":[]}`} {
		if !CaptureOutputReady(s, true) {
			t.Fatal(s)
		}
		scores := []float64{}
		findings := []skillmodel.EvalFinding{}
		if !RecordValidationPass(AgentOutcome{Text: s}, &scores, &findings) {
			t.Fatal(s)
		}
		if !reflect.DeepEqual(scores, []float64{100}) {
			t.Fatal(scores)
		}
		if len(findings) != 0 {
			t.Fatal(findings)
		}
	}
	for _, s := range []string{"", "not json", "[{}]", "[null]", `{"error":"failed","details":[]}`} {
		if CaptureOutputReady(s, true) {
			t.Fatal(s)
		}
		scores := []float64{}
		findings := []skillmodel.EvalFinding{}
		if RecordValidationPass(AgentOutcome{Text: s}, &scores, &findings) {
			t.Fatal(s)
		}
		if len(scores) != 0 {
			t.Fatal(scores)
		}
	}
}
func TestSourceFailedImplementationCannotProduceValidationSummary(t *testing.T) {
	if _, e := ImplementationSummary(AgentOutcome{Errored: true}); e == nil {
		t.Fatal("failed implementation summarized")
	}
}
func TestFinishValidationPurePortionOfSourceEvidenceCase(t *testing.T) {
	for _, ss := range [][]string{{"[]"}, {"not json"}, {`[{"issue":`}, {"[{}]"}, {"[]", "not json"}, {"not json", "[]"}, {"[]", "[]"}} {
		var scores []float64
		var findings []skillmodel.EvalFinding
		for _, s := range ss {
			RecordValidationPass(AgentOutcome{Text: s}, &scores, &findings)
		}
		v := FinishValidation(skillmodel.EvalValidationState{Status: "running"}, nil, scores, findings, uint32(len(ss)))
		status, score := "error", 0.0
		if len(scores) == len(ss) {
			status, score = "done", 100
		}
		if v.Status != status {
			t.Fatal(v)
		}
		if v.Score != score {
			t.Fatal(v)
		}
	}
}
func TestSourceBoundaryControls(t *testing.T) {
	if IsSafeName("a/b") || !IsSafeName("A_1-") || ShortID("A-1_éB.C!2d") != "a1bc2d" || SanitizeName("é🙂") != "skill" {
		t.Fatal("names")
	}
	if BestIter(nil) != 1 || BestIter([]HistoryEntry{{5, "", math.NaN()}, {7, "", 1}}) != 7 {
		t.Fatal("best NaN")
	}
	p := filepath.Join(t.TempDir(), "invalid")
	_ = os.WriteFile(p, []byte{255}, 0600)
	if _, ok := ReadCaptureOutput(p, false); ok {
		t.Fatal("invalid UTF8 read")
	}
	if _, e := os.Stat(p); e != nil {
		t.Fatal("invalid file removed", e)
	}
	if _, ok := ParseImprovement(`{"skill":"x","skill":"y"}`); ok {
		t.Fatal("typed duplicate")
	}
	f, ok := ParseFindings(`[{"issue":"first","issue":"last","severity":"warn"}] trailing`)
	if !ok || f[0].Issue != "last" {
		t.Fatal(f, ok)
	}
	if _, ok := ParseFindings(`[{"issue":"x","severity":null}]`); ok {
		t.Fatal("typed null accepted")
	}
	f, ok = ParseFindings(`{"findings":[{"issue":" x ","location":"","path":"p"}]}`)
	if !ok || f[0].Issue != "x" || f[0].Location == nil || *f[0].Location != "" {
		t.Fatal(f)
	}
	v := FinishValidation(skillmodel.EvalValidationState{}, nil, nil, nil, 0)
	if !math.IsNaN(v.Score) || !v.Passed {
		t.Fatal("source zero-passes quirk", v)
	}
}
