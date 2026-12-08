package budget

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"testing"
)

func TestRustBudgetFloatBitPatternOracle(t *testing.T) {
	raw, e := os.ReadFile("testdata/float-source.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte{'\n'}) {
		var c struct {
			ID       string `json:"id"`
			Bits     string `json:"bits"`
			Fixed    string `json:"fixed_two"`
			Warning  bool   `json:"warning"`
			Exceeded bool   `json:"exceeded"`
		}
		if e := json.Unmarshal(line, &c); e != nil {
			t.Fatal(e)
		}
		bits, e := strconv.ParseUint(c.Bits, 10, 64)
		if e != nil {
			t.Fatal(e)
		}
		v := math.Float64frombits(bits)
		t.Run(c.ID, func(t *testing.T) {
			if got := fixedUSD(v); got != c.Fixed {
				t.Fatalf("bits=%d got %s want %s", bits, got, c.Fixed)
			}
			r := makeRow("workspace", "a", nil, 1, v)
			if r.Warning != c.Warning || r.Exceeded != c.Exceeded {
				t.Fatal(r, c)
			}
		})
	}
}
