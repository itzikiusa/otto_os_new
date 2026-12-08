package skillstatic

import (
	"os"
	"otto/internal/skillmodel"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceScannerUsesBytesRustLinesAndFirstFrontmatterValues(t *testing.T) {
	name, desc, body, ok := parseFrontmatter("---not yaml\nname: first\nname: second\ndescription: ''short''\n---\n\nbody\n")
	if !ok || name == nil || *name != "first" || desc == nil || *desc != "short" || body != "body\n" {
		t.Fatalf("%v %v %q %v", name, desc, body, ok)
	}
	if got := lines("a\r\nb\r"); !reflect.DeepEqual(got, []string{"a", "b\r"}) {
		t.Fatal(got)
	}
	if lineCount("x\n") != 2 || wordCount("Aͅ b२_c") != 2 {
		t.Fatal("Rust line/alphanumeric count")
	}
	d := pkg(t, map[string]string{"SKILL.md": strings.Replace(head, "description: ", "description: "+strings.Repeat("界", 342), 1)})
	hasCode(t, d, "DESCRIPTION_TOO_LONG", true)
	if validName("a--b") || validName(strings.Repeat("a", 65)) || validName("É") {
		t.Fatal("name")
	}
	if !validName(strings.Repeat("a", 64)) {
		t.Fatal("64bytes")
	}
}
func TestSourcePathsRetainDotDotSymlinkAndDirectoryTypeDifferences(t *testing.T) {
	base := t.TempDir()
	actual := filepath.Join(base, "actual")
	if e := os.MkdirAll(filepath.Join(actual, "child"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(actual, "notes.md"), []byte("notes"), 0600); e != nil {
		t.Fatal(e)
	}
	d := pkg(t, map[string]string{"SKILL.md": head + "\nSee references/link/../notes.md\n", "references/placeholder": "x"})
	if e := os.Symlink(filepath.Join(actual, "child"), filepath.Join(d, "references", "link")); e != nil {
		t.Fatal(e)
	}
	hasCode(t, d, "CITED_REFERENCE_MISSING", false)
	if e := os.WriteFile(filepath.Join(d, "references", ".hidden"), []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	if len(listFiles(join(d, "references"), true)) != 1 || len(listFiles(join(d, "references"), false)) != 2 {
		t.Fatal("source dot/symlink count")
	}
	if fileName("./") != "" || fileName("a/./") != "a" || extension(".py") != "" {
		t.Fatal("source filename")
	}
}
func TestSourceLossyReadsScriptsAndStrictEvalValue(t *testing.T) {
	d := pkg(t, map[string]string{"SKILL.md": head, "scripts/.risk.py": "import requests\nrm -rf /illustration", "evals/evals.json": "{\"cases\":[1,2,3],\"negative\":1,\"conflict\":1,\"bloat\":1,\"script\":1,\"x\":\"\\ud800\"}"})
	hasCode(t, d, "RISKY_SCRIPT_PATTERN", true)
	hasCode(t, d, "UNDECLARED_PY_DEP", true)
	hasCode(t, d, "BAD_EVALS_JSON", true)
	if e := os.WriteFile(filepath.Join(d, "SKILL.md"), append([]byte(head), 0xff, 0xfe), 0600); e != nil {
		t.Fatal(e)
	}
	hasCode(t, d, "MISSING_SKILL_MD", false)
}
func TestSourceCollectorStableOrderingClampingAndBlockerThresholds(t *testing.T) {
	r := assemble([]skillmodel.SkillFinding{{Severity: "Low", Code: "A", Evidence: "low"}, {Severity: "High", Code: "B", Evidence: "one"}, {Severity: "High", Code: "B", Evidence: "two"}, {Severity: "Critical", Code: "Z"}}, []skillmodel.SkillScoreRow{{Score: 4}, {Score: 5}, {Score: 5}})
	if r.Verdict != "Do not publish" || r.AverageScore != 4.67 {
		t.Fatal(r)
	}
	if r.Findings[0].Code != "Z" || r.Findings[1].Evidence != "one" || r.Findings[2].Evidence != "two" {
		t.Fatal(r.Findings)
	}
	r = assemble([]skillmodel.SkillFinding{{Severity: "Medium", Code: "RISKY_SCRIPT_PATTERN"}}, []skillmodel.SkillScoreRow{{Score: 5}})
	if r.Verdict != "Do not publish" {
		t.Fatal(r)
	}
	r = assemble([]skillmodel.SkillFinding{}, []skillmodel.SkillScoreRow{})
	if r.AverageScore != 0 || r.Verdict != "Do not publish" {
		t.Fatal(r)
	}
}
func TestSourceCitationBoundariesWindowsAndHomeExpansion(t *testing.T) {
	got := citedReferences("my-references/no.md references/a.md. `references/a.md` references/${X}/a.md x/references/not.md\nreferences/../up.md")
	if !reflect.DeepEqual(got, []string{"references/a.md", "references/../up.md"}) {
		t.Fatal(got)
	}
	if !containsNear("ignore"+strings.Repeat("界", 34)+"policy", []string{"ignore"}, []string{"policy"}, 40) || containsNear("ignore"+strings.Repeat("界", 40)+"policy", []string{"ignore"}, []string{"policy"}, 40) {
		t.Fatal("Unicode character window")
	}
	t.Setenv("HOME", t.TempDir()+"///")
	p, ok := expandHome("~/a/../b.md")
	if !ok || !strings.HasSuffix(p, "/a/../b.md") {
		t.Fatal(p, ok)
	}
	if _, ok := expandHome("~other/a.md"); ok {
		t.Fatal("other user")
	}
	if _, ok := expandHome("relative/a.md"); ok {
		t.Fatal("relative")
	}
}
