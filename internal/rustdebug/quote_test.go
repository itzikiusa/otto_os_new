package rustdebug

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestQuoteMatchesActualRustDebugOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/rust-debug.json")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != "2e161ac29b4fc44ebd635a026025f071acd708833e38dcdf754a33bdbf4d5308" {
		t.Fatal("actual coordinator Rust oracle changed without review")
	}
	var oracle struct {
		Ranges   [][2]rune         `json:"unicode_escape_ranges"`
		Fixtures map[string]string `json:"fixtures"`
	}
	if json.Unmarshal(raw, &oracle) != nil {
		t.Fatal("bad oracle")
	}
	if len(oracle.Ranges) != len(rustDebugRanges) {
		t.Fatal("missing actual Rust Unicode ranges")
	}
	for i, want := range oracle.Ranges {
		if rustDebugRanges[i] != want {
			t.Fatalf("Rust range%d drift", i)
		}
	}
	for input, want := range oracle.Fixtures {
		if got := Quote(input); got != want {
			t.Fatalf("Rust Debug key escaped differently: got%q want%q", got, want)
		}
	}
}
