package orderedjson

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestMaterializedObserverRetainsSourceOracleValueOnce(t *testing.T) {
	raw, e := os.ReadFile("testdata/numbers-source.ndjson")
	if e != nil {
		t.Fatal(e)
	}
	for i, row := range bytes.Split(bytes.TrimSpace(raw), []byte{'\n'}) {
		var v struct {
			Result struct {
				Value json.RawMessage `json:"value"`
			} `json:"result"`
		}
		if e = json.Unmarshal(row, &v); e != nil {
			t.Fatal(e)
		}
		observed, e := DecodeMaterialized(v.Result.Value)
		if e != nil {
			t.Fatal(i, e)
		}
		encoded, e := Marshal(observed)
		if e != nil || !bytes.Equal(encoded, v.Result.Value) {
			t.Fatalf("row%d got%s want%s err%v", i, encoded, v.Result.Value, e)
		}
	}
}
func TestMaterializedObserverRetainsKindsAndOrder(t *testing.T) {
	raw := []byte(`{"z":1.0,"u":18446744073709551615,"negative":-0.0,"a":8.016964310355092e-172,"z":2.0}`)
	v, e := DecodeMaterialized(raw)
	if e != nil {
		t.Fatal(e)
	}
	o := v.(*Object)
	var keys []string
	o.Range(func(k string, v any) bool { keys = append(keys, k); return true })
	if len(keys) != 4 || keys[0] != "z" || keys[3] != "a" {
		t.Fatal(keys)
	}
	if f, _ := o.Get("z"); f != float64(2) {
		t.Fatalf("f64 kind %T %v", f, f)
	}
	if u, _ := o.Get("u"); u != json.Number("18446744073709551615") {
		t.Fatalf("u64 kind %T %v", u, u)
	}
	if n, _ := o.Get("negative"); !math.Signbit(n.(float64)) {
		t.Fatal(n)
	}
	out, e := Marshal(v)
	if e != nil || string(out) != `{"z":2.0,"u":18446744073709551615,"negative":-0.0,"a":8.016964310355092e-172}` {
		t.Fatal(string(out), e)
	}
}
func TestMaterializedObserverRejectsInvalidProjection(t *testing.T) {
	for _, s := range []string{"1 trailing", "{", `{"n":1e400}`, "18446744073709551616"} {
		if _, e := DecodeMaterialized([]byte(s)); e == nil {
			t.Fatal(s)
		}
	}
}
