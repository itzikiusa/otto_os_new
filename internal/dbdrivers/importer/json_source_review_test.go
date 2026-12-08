package importer

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestSourceJSONValueAcceptanceOrderAndDuplicateMaterialization(t *testing.T) {
	for _, f := range []Format{JSON, NDJSON} {
		for _, bad := range []string{`{"x":1e400}`, `{"x":"\ud800"}`, `{"x":` + strings.Repeat("[", 129) + "0" + strings.Repeat("]", 129) + `}`} {
			input := bad
			if f == JSON {
				input = "[" + bad + "]"
			}
			if _, e := ParseRows(f, []byte(input)); e == nil {
				t.Errorf("source %s accepted %s", f, input)
			}
		}
		input := `{"z":1,"a":2,"z":3}`
		if f == JSON {
			input = "[" + input + "]"
		}
		got, e := ParseRows(f, []byte(input))
		if e != nil {
			t.Fatal(e)
		}
		if !reflect.DeepEqual(got.Columns, []string{"z", "a"}) || !reflect.DeepEqual(got.Rows, [][]any{{json.Number("3"), json.Number("2")}}) {
			t.Errorf("source insertion/duplicate order: %#v", got)
		}
	}
}
func TestJSONImportUsesPinnedSourceNumericMaterializationExactlyOnce(t *testing.T) {
	inputs, e := os.ReadFile("../../orderedjson/testdata/number-inputs.ndjson")
	if e != nil {
		t.Fatal(e)
	}
	oracle, e := os.ReadFile("../../orderedjson/testdata/numbers-source.ndjson")
	if e != nil {
		t.Fatal(e)
	}
	outputs := bytes.Split(bytes.TrimSpace(oracle), []byte{'\n'})
	for i, line := range bytes.Split(bytes.TrimSpace(inputs), []byte{'\n'}) {
		var in struct {
			Bytes []byte `json:"bytes"`
		}
		var out struct {
			Result struct {
				Value json.RawMessage `json:"value"`
			} `json:"result"`
		}
		if e = json.Unmarshal(line, &in); e != nil {
			t.Fatal(e)
		}
		if e = json.Unmarshal(outputs[i], &out); e != nil {
			t.Fatal(e)
		}
		table, e := ParseRows(JSON, append(append([]byte{'['}, in.Bytes...), ']'))
		if e != nil {
			t.Fatal(e)
		}
		want := strings.TrimSuffix(strings.TrimPrefix(string(out.Result.Value), `{"value":`), "}")
		got, e := SQLLiteral(table.Rows[0][0], Clickhouse)
		if e != nil {
			t.Fatal(e)
		}
		if got != want {
			t.Errorf("source numeric row%d: %s != %s", i, got, want)
		}
	}
	got, e := ParseRows(JSON, []byte(`[{"payload":{"z":1.0,"a":-0}}]`))
	if e != nil {
		t.Fatal(e)
	}
	lit, e := SQLLiteral(got.Rows[0][0], Postgres)
	if e != nil || lit != `'{"z":1.0,"a":-0.0}'` {
		t.Errorf("nested source Value literal %s %v", lit, e)
	}
}

// Original source tests sparse_json_import_keeps_small_union_order_and_nulls
// and parse_ndjson_keeps_json_types_and_unions_keys retain every predicate.
func TestOriginalSourceJSONUnionAndNDJSONPredicates(t *testing.T) {
	got, e := ParseRows(JSON, []byte(`[{"z":1},{"a":2},{"z":3}]`))
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(got.Columns, []string{"z", "a"}) || !reflect.DeepEqual(got.Rows, [][]any{{json.Number("1"), nil}, {nil, json.Number("2")}, {json.Number("3"), nil}}) {
		t.Fatal(got)
	}
	got, e = ParseRows(NDJSON, []byte("{\"id\":1,\"name\":\"Ada\"}\n{\"id\":2,\"active\":true}\n"))
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(got.Columns, []string{"id", "name", "active"}) || !reflect.DeepEqual(got.Rows[0], []any{json.Number("1"), "Ada", nil}) || !reflect.DeepEqual(got.Rows[1], []any{json.Number("2"), nil, true}) {
		t.Fatal(got)
	}
}
