package vault

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestFrozenSourceYAMLOracle(t *testing.T) {
	raw, e := os.ReadFile("testdata/yaml-inputs.json")
	if e != nil {
		t.Fatal(e)
	}
	var inputs []struct{ Name, Content string }
	if e = json.Unmarshal(raw, &inputs); e != nil {
		t.Fatal(e)
	}
	raw, e = os.ReadFile("testdata/yaml-source.json")
	if e != nil {
		t.Fatal(e)
	}
	var expected []struct {
		Name   string
		Parsed json.RawMessage
	}
	if e = json.Unmarshal(raw, &expected); e != nil {
		t.Fatal(e)
	}
	if len(inputs) != len(expected) {
		t.Fatal("fixture length mismatch")
	}
	decode := func(b []byte) any {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		var v any
		if e := d.Decode(&v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	for i, in := range inputs {
		if expected[i].Name != in.Name {
			t.Fatal("fixture identity mismatch")
		}
		t.Run(in.Name, func(t *testing.T) {
			n := ParseNote(in.Content)
			got, e := json.Marshal(n)
			if e != nil {
				t.Fatal(e)
			}
			if !reflect.DeepEqual(decode(got), decode(expected[i].Parsed)) {
				t.Fatalf("source mismatch\ngot %s\nwant %s", got, expected[i].Parsed)
			}
		})
	}
}
