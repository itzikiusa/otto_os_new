package skillstatic

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSourceLedgerAndBundledFixtureBytes(t *testing.T) {
	raw, e := os.ReadFile("source-cases.json")
	if e != nil {
		t.Fatal(e)
	}
	var v struct {
		CaseCount      int `json:"case_count"`
		AssertionCount int `json:"assertion_macro_count"`
		Cases          []struct {
			Assertions []json.RawMessage `json:"source_assertions"`
		} `json:"cases"`
		Fixtures []struct{ Path, SHA256 string } `json:"fixtures"`
	}
	if e = json.Unmarshal(raw, &v); e != nil {
		t.Fatal(e)
	}
	if v.CaseCount != 14 || len(v.Cases) != 14 || v.AssertionCount != 27 {
		t.Fatal("source case inventory drift")
	}
	n := 0
	for _, c := range v.Cases {
		n += len(c.Assertions)
	}
	if n != 27 {
		t.Fatal(n)
	}
	for _, f := range v.Fixtures {
		rel, e := filepath.Rel("internal/skillstatic", f.Path)
		if e != nil {
			t.Fatal(e)
		}
		b, e := os.ReadFile(rel)
		if e != nil {
			t.Fatal(e)
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != f.SHA256 {
			t.Fatalf("changed fixture %s", f.Path)
		}
	}
}
