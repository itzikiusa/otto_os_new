package rustfloat

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestMaxActualRustBitMatrix(t *testing.T) {
	f, e := os.Open("../serdejson/testdata/rustfloat-max-source.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	n := 0
	for scanner.Scan() {
		var v struct {
			ID  string `json:"id"`
			A   uint64 `json:"a_bits"`
			B   uint64 `json:"b_bits"`
			Max uint64 `json:"max_bits"`
		}
		if e = json.Unmarshal(scanner.Bytes(), &v); e != nil {
			t.Fatal(e)
		}
		got := math.Float64bits(Max(math.Float64frombits(v.A), math.Float64frombits(v.B)))
		if got != v.Max {
			t.Fatalf("%s got %016x want %016x", v.ID, got, v.Max)
		}
		n++
	}
	if e = scanner.Err(); e != nil {
		t.Fatal(e)
	}
	if n != 256 {
		t.Fatal("missing source pairs", n)
	}
}
