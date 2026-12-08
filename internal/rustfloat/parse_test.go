package rustfloat

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"testing"
)

func TestFrozenRustF64ParseOracle(t *testing.T) {
	raw, e := os.ReadFile("testdata/rust-f64-parse.json")
	if e != nil {
		t.Fatal(e)
	}
	var oracle struct {
		Cases []struct {
			Input string `json:"input"`
			Bits  string `json:"bits_hex_or_none"`
		} `json:"cases"`
	}
	if e = json.Unmarshal(raw, &oracle); e != nil {
		t.Fatal(e)
	}
	for _, tc := range oracle.Cases {
		got, ok := Parse(tc.Input)
		if tc.Bits == "None" {
			if ok {
				t.Fatal(tc.Input, got)
			}
			continue
		}
		if !ok || fmt.Sprintf("%016x", math.Float64bits(got)) != tc.Bits {
			t.Fatal(tc.Input, got, ok, tc.Bits)
		}
	}
}
