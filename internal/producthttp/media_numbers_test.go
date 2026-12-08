package producthttp

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestMediaTypedCoordinatesMatchPinnedSourceF64Oracle(t *testing.T) {
	t.Parallel()
	b, e := os.ReadFile("../serdejson/testdata/f64-alias-oracle.json")
	if e != nil {
		t.Fatal(e)
	}
	var corpus []struct {
		ID, Schema string
		Raw        []byte
		Result     struct {
			Category string
			Value    json.RawMessage
		}
	}
	if e = json.Unmarshal(b, &corpus); e != nil {
		t.Fatal(e)
	}
	visited := 0
	for _, c := range corpus {
		if c.Schema != "f64" {
			continue
		}
		visited++
		t.Run(c.ID, func(t *testing.T) {
			got, e := mediaCoordinate(c.Raw)
			if c.Result.Category != "ok" {
				if e == nil {
					t.Fatal("source-rejected coordinate accepted", string(c.Raw), got)
				}
				return
			}
			var expected float64
			if e := json.Unmarshal(c.Result.Value, &expected); e != nil {
				t.Fatal(e)
			}
			if e != nil || math.Float64bits(got) != math.Float64bits(expected) {
				t.Fatalf("raw%s: got%x want%x err%v", c.Raw, math.Float64bits(got), math.Float64bits(expected), e)
			}
		})
	}
	if visited == 0 {
		t.Fatal("source oracle was not exercised")
	}
}
