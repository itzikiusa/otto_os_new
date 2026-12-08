package apiclient

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"reflect"
	"testing"
)

func TestRequestOwnedValuesPreserveOrderAndCurrentMutations(t *testing.T) {
	var in UpsertRequest
	raw := `{"name":"Order","method":"GET","url":"http://example.invalid","headers":[{"b":1,"a":2,"nested":{"z":1,"a":2},"b":3}],"query":[{"value":"v","key":"q"}],"auth":{"z":1,"type":"none","a":2}}`
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		t.Fatal(err)
	}
	row := in.Headers.([]any)[0].(map[string]any)
	if row["b"] != json.Number("3") {
		t.Fatal("public map view or source duplicate replacement changed", row)
	}
	if got := requestValueText(in.Headers, in.valueOrder.headers); got != `[{"b":3,"a":2,"nested":{"z":1,"a":2}}]` {
		t.Fatal(got)
	}
	row["b"] = json.Number("4")
	delete(row, "a")
	row["c"] = "added"
	row["nested"].(map[string]any)["z"] = json.Number("9")
	want := `[{"b":4,"nested":{"z":9,"a":2},"c":"added"}]`
	if got := requestValueText(in.Headers, in.valueOrder.headers); got != want {
		t.Fatal("retained order overrode current mutation", got)
	}
	encoded, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["headers"]) != want || string(fields["auth"]) != `{"z":1,"type":"none","a":2}` {
		t.Fatal(string(encoded))
	}
}
func TestRequestOwnedValuesMaterializeSourceNumbersOnce(t *testing.T) {
	for _, number := range []string{"-0.0", "1.0", "1e-7", "1.001e-310", "2.109808898695963e16", "18446744073709551615"} {
		raw := `[{"z":` + number + `,"a":1}]`
		expected, err := orderedjson.Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		want, err := orderedjson.Marshal(expected)
		if err != nil {
			t.Fatal(err)
		}
		var in UpsertRequest
		if err := json.Unmarshal([]byte(`{"name":"n","method":"GET","url":"http://example.invalid","headers":`+raw+`}`), &in); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3; i++ {
			if got := requestValueText(in.Headers, in.valueOrder.headers); got != string(want) {
				t.Fatal(number, got, string(want))
			}
		}
	}
}
func TestRequestToExecuteOwnsCompatibleMapsAndRetainedOrder(t *testing.T) {
	var in UpsertRequest
	if err := json.Unmarshal([]byte(`{"name":"n","method":"GET","url":"http://example.invalid","headers":[{"value":"v","enabled":true,"key":"X"}]}`), &in); err != nil {
		t.Fatal(err)
	}
	saved := Request{Headers: in.Headers, valueOrder: in.valueOrder}
	exec := requestToExecute(saved)
	exec.Headers.([]any)[0].(map[string]any)["value"] = "updated"
	if got := requestValueText(exec.Headers, exec.valueOrder.headers); got != `[{"value":"updated","enabled":true,"key":"X"}]` {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(saved.Headers, in.Headers) || saved.Headers.([]any)[0].(map[string]any)["value"] != "v" {
		t.Fatal("execute clone mutated saved public view")
	}
}

func TestRequestOwnedDuplicateRowsKeepDistinctLayoutsThroughMoveAndClone(t *testing.T) {
	var in UpsertRequest
	if err := json.Unmarshal([]byte(`{"name":"n","method":"GET","url":"http://example.invalid","headers":[{"z":1,"a":2},{"a":2,"z":1}],"query":[1000000000000000.1,1.0]}`), &in); err != nil {
		t.Fatal(err)
	}
	rows := in.Headers.([]any)
	rows[0], rows[1] = rows[1], rows[0]
	want := `[{"a":2,"z":1},{"z":1,"a":2}]`
	if got := requestValueText(in.Headers, in.valueOrder.headers); got != want {
		t.Fatal("same-content maps lost their distinct identity/layout", got)
	}
	numbers := in.Query.([]any)
	numbers[0], numbers[1] = numbers[1], numbers[0]
	if got := requestValueText(in.Query, in.valueOrder.query); got != `[1.0,1000000000000000.0]` {
		t.Fatal("moved materialized float reparsed", got)
	}
	saved := Request{Headers: in.Headers, Query: in.Query, valueOrder: in.valueOrder}
	exec := requestToExecute(saved)
	if got := requestValueText(exec.Headers, exec.valueOrder.headers); got != want {
		t.Fatal("clone lost moved layouts", got)
	}
	clonedRows := exec.Headers.([]any)
	clonedRows[0], clonedRows[1] = clonedRows[1], clonedRows[0]
	clonedRows[0].(map[string]any)["z"] = json.Number("9")
	if got := requestValueText(exec.Headers, exec.valueOrder.headers); got != `[{"z":9,"a":2},{"a":2,"z":1}]` {
		t.Fatal("clone identity association stale", got)
	}
	if got := requestValueText(saved.Headers, saved.valueOrder.headers); got != want {
		t.Fatal("clone mutated saved field layout/view", got)
	}
}
