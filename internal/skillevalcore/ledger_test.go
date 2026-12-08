package skillevalcore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"otto/internal/skillmodel"
	"strings"
	"testing"
)

func TestExactSourcePromptFixtures(t *testing.T) {
	outputs := map[string]string{
		"impl-prompt.txt":       BuildImplPrompt("name", "body", "task", "/tmp/out"),
		"validation-prompt.txt": BuildValidationPrompt("dim", "criteria", "/tmp/out", nil),
		"improver-prompt.txt":   BuildImproverPrompt("task", []HistoryEntry{{1, "body", 80}}, []DimensionFinding{{"security", skillmodel.EvalFinding{Severity: "fail", Issue: "issue", Suggestion: "fix"}}}, "/tmp/out"),
	}
	for file, got := range outputs {
		raw, e := os.ReadFile("testdata/" + file)
		if e != nil {
			t.Fatal(e)
		}
		if got != string(raw) {
			t.Fatalf("source prompt text differs: %s\ngot %q\nwant %q", file, got, string(raw))
		}
	}
}
func TestSourceCaseLedgerIntegrity(t *testing.T) {
	raw, e := os.ReadFile("source-cases.json")
	if e != nil {
		t.Fatal(e)
	}
	var m struct {
		CaseCount      int `json:"case_count"`
		AssertionCount int `json:"assertion_macro_count"`
		Cases          []struct {
			GoTest     string                                `json:"go_test"`
			GoFile     string                                `json:"go_file"`
			GoLine     int                                   `json:"go_line"`
			Assertions []struct{ Expression, SHA256 string } `json:"source_assertions"`
		} `json:"cases"`
		GoFiles  map[string]string `json:"go_files"`
		Fixtures []struct{ Path, SHA256 string }
	}
	if e = json.Unmarshal(raw, &m); e != nil {
		t.Fatal(e)
	}
	if m.CaseCount != 11 || len(m.Cases) != 11 || m.AssertionCount != 39 {
		t.Fatal("source inventory drift")
	}
	count := 0
	for _, c := range m.Cases {
		data, e := os.ReadFile("../../" + c.GoFile)
		if e != nil {
			t.Fatal(e)
		}
		lines := strings.Split(string(data), "\n")
		if c.GoLine < 1 || c.GoLine > len(lines) || !strings.Contains(lines[c.GoLine-1], "func "+c.GoTest+"(") {
			t.Fatal("stale Go case reference", c.GoTest)
		}
		for _, a := range c.Assertions {
			count++
			s := sha256.Sum256([]byte(a.Expression))
			if hex.EncodeToString(s[:]) != a.SHA256 {
				t.Fatal("source expression drift")
			}
		}
	}
	if count != 39 {
		t.Fatal(count)
	}
	check := func(path, want string) {
		data, e := os.ReadFile("../../" + path)
		if e != nil {
			t.Fatal(e)
		}
		s := sha256.Sum256(data)
		if hex.EncodeToString(s[:]) != want {
			t.Fatal("file snapshot drift", path)
		}
	}
	for path, want := range m.GoFiles {
		check(path, want)
	}
	for _, f := range m.Fixtures {
		check(f.Path, f.SHA256)
	}
}
