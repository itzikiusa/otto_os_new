package outward

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"otto/internal/orderedjson"
	"testing"
)

// This fixture is emitted by the independently verified exact source extraction.
// Evaluate the original inputs once: re-parsing Rust's emitted args would apply
// source float materialization twice and would test a different boundary.
func TestDangerousDetailExactSourceOracle(t *testing.T) {
	read := func(path, hash string) []byte {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != hash {
			t.Fatalf("%s changed without source capture provenance", path)
		}
		return raw
	}
	var inputs []struct {
		ID, Tool string
		Args     json.RawMessage
	}
	var source []struct {
		ID, Tool, Result string
	}
	if err := json.Unmarshal(read("testdata/approval-details-inputs.json", "caa01c1e886105406b7f1abfccfa8dec5884bac79ec050a3a32afdbd04e80f2d"), &inputs); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(read("testdata/approval-details-source.json", "780be5dfb535d20ff6aba32e8a3e18df541dcc6181187c04230ba73e6ea465af"), &source); err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 358 || len(source) != len(inputs) {
		t.Fatalf("source cases=%d inputs=%d, expected358", len(source), len(inputs))
	}
	seen := map[string]bool{}
	for i, input := range inputs {
		row := source[i]
		if seen[input.ID] || row.ID != input.ID || row.Tool != input.Tool {
			t.Fatalf("source/input identity mismatch at%d: %q/%q", i, input.ID, row.ID)
		}
		seen[input.ID] = true
		t.Run(input.ID, func(t *testing.T) {
			args, err := orderedjson.Decode(input.Args)
			if err != nil {
				t.Fatal(err)
			}
			if got := DangerousDetail(input.Tool, args); got != row.Result {
				t.Fatalf("exact source text differs:\n got %q\nwant %q", got, row.Result)
			}
		})
	}
}
