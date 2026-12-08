package retention

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// This checks manifest integrity, not behavioral equivalence. The referenced
// actual SQLite cases run independently as ordinary tests in this package.
func TestSourceAssertionReferenceIntegrity(t *testing.T) {
	raw, e := os.ReadFile("source-assertions.json")
	if e != nil {
		t.Fatal(e)
	}
	type reference struct {
		Line       int    `json:"line"`
		EndLine    int    `json:"end_line"`
		Expression string `json:"expression"`
		SHA256     string `json:"sha256"`
	}
	var m struct {
		CaseCount      int               `json:"case_count"`
		AssertionCount int               `json:"assertion_macro_count"`
		Files          map[string]string `json:"go_file_sha256"`
		Cases          []struct {
			GoFile     string `json:"go_file"`
			Assertions []struct {
				Go reference `json:"go"`
			} `json:"assertions"`
		} `json:"cases"`
	}
	if e = json.Unmarshal(raw, &m); e != nil {
		t.Fatal(e)
	}
	if m.CaseCount != 12 || len(m.Cases) != 12 || m.AssertionCount != 53 {
		t.Fatal("source inventory changed without reconciliation")
	}
	content := map[string]string{}
	for path, expected := range m.Files {
		data, e := os.ReadFile("../../" + path)
		if e != nil {
			t.Fatal(e)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != expected {
			t.Fatal("stale Go assertion file hash", path)
		}
		content[path] = string(data)
	}
	n := 0
	for _, c := range m.Cases {
		for _, a := range c.Assertions {
			n++
			r := a.Go
			lines := strings.Split(content[c.GoFile], "\n")
			if r.Line < 1 || r.EndLine < r.Line || r.EndLine > len(lines) {
				t.Fatal("bad assertion coordinates", r)
			}
			if !strings.Contains(strings.Join(lines[r.Line-1:r.EndLine], "\n"), r.Expression) {
				t.Fatal("stale assertion reference", r.Line)
			}
			sum := sha256.Sum256([]byte(r.Expression))
			if hex.EncodeToString(sum[:]) != r.SHA256 {
				t.Fatal("stale assertion expression hash", r.Line)
			}
		}
	}
	if n != 53 {
		t.Fatal(n)
	}
}
