package monitor

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func sourcePodJSON(t *testing.T) string {
	t.Helper()
	p := snap("p", "api-1234567890", 0, "", 0)
	raw, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	return string(raw)
}
func TestSourceSnapshotTypedJSONRequiredDefaultAndMapRules(t *testing.T) {
	raw := sourcePodJSON(t)
	var p PodSnap
	if e := json.Unmarshal([]byte(raw), &p); e != nil {
		t.Fatal(e)
	}
	for _, field := range []string{"namespace", "name", "phase", "ready", "owner_kind", "owner", "workload_kind", "workload", "node", "containers", "mem_limit", "cpu_request", "images", "labels", "created", "deleting"} {
		var values map[string]json.RawMessage
		if e := json.Unmarshal([]byte(raw), &values); e != nil {
			t.Fatal(e)
		}
		delete(values, field)
		bad, e := json.Marshal(values)
		if e != nil {
			t.Fatal(e)
		}
		if e = json.Unmarshal(bad, &p); e == nil {
			t.Fatalf("source required snapshot field %s accepted missing", field)
		}
	}
	var values map[string]json.RawMessage
	json.Unmarshal([]byte(raw), &values)
	for _, field := range []string{"first_port", "pod_reason", "version"} {
		delete(values, field)
	}
	legacy, _ := json.Marshal(values)
	if e := json.Unmarshal(legacy, &p); e != nil || p.FirstPort != nil || p.PodReason != "" || p.Version != "" {
		t.Fatal(p, e)
	}
	for _, field := range []string{"containers", "images", "labels"} {
		json.Unmarshal([]byte(raw), &values)
		values[field] = json.RawMessage("null")
		bad, _ := json.Marshal(values)
		if e := json.Unmarshal(bad, &p); e == nil {
			t.Fatal(field, "accepted null")
		}
	}
	// Known struct duplicates fail, but map-key duplicates retain the last valid
	// value and still validate an earlier invalid value before replacement.
	duplicate := strings.Replace(raw, `"namespace":"ns"`, `"namespace":"first","namespace":"ns"`, 1)
	if e := json.Unmarshal([]byte(duplicate), &p); e == nil {
		t.Fatal("duplicate known struct field")
	}
	var s Snapshot
	value := `{"ns/p":` + raw + `,"ns/p":` + strings.Replace(raw, `"name":"p"`, `"name":"last"`, 1) + `}`
	if e := json.Unmarshal([]byte(value), &s); e != nil || len(s) != 1 || s["ns/p"].Name != "last" {
		t.Fatal(s, e)
	}
	if e := json.Unmarshal([]byte(`{"ns/p":{},"ns/p":`+raw+`}`), &s); e == nil {
		t.Fatal("invalid first duplicate map value ignored")
	}
	if e := json.Unmarshal([]byte(`{"\ud800":`+raw+`}`), &s); e == nil {
		t.Fatal("invalid map key Unicode")
	}
	if e := json.Unmarshal([]byte("null"), &s); e == nil {
		t.Fatal("null snapshot map")
	}
	if b, e := json.Marshal(Snapshot(nil)); e != nil || string(b) != "{}" {
		t.Fatal(string(b), e)
	}
}
func TestSourceSnapshotNestedMapRetainsIgnoredAny(t *testing.T) {
	raw := sourcePodJSON(t)
	container := `{"restarts":0,"last_reason":"","last_exit":0,"last_finished":null,"waiting_reason":"","unused":"\ud800","deep":` + strings.Repeat("[", 200) + "0" + strings.Repeat("]", 200) + `}`
	var fields map[string]json.RawMessage
	json.Unmarshal([]byte(raw), &fields)
	fields["containers"] = json.RawMessage(`{"main":` + container + `}`)
	withIgnored, e := json.Marshal(fields)
	if e != nil {
		t.Fatal(e)
	}
	var p PodSnap
	if e = json.Unmarshal(withIgnored, &p); e != nil || len(p.Containers) != 1 {
		t.Fatal("source typed map's nested unknown fields are IgnoredAny", e)
	}
	fields["containers"] = json.RawMessage(`{"main":{"restarts":0,"last_reason":"\ud800","last_exit":0,"waiting_reason":""}}`)
	bad, _ := json.Marshal(fields)
	if e = json.Unmarshal(bad, &p); e == nil {
		t.Fatal("known nested string Unicode")
	}
	fields["containers"] = json.RawMessage(`{"main":{},"main":` + container + `}`)
	bad, _ = json.Marshal(fields)
	if e = json.Unmarshal(bad, &p); e == nil {
		t.Fatal("first invalid map value must validate")
	}
	fields["containers"] = json.RawMessage(`{"main":{"restarts":0,"last_reason":"","last_exit":2147483648,"waiting_reason":""}}`)
	bad, _ = json.Marshal(fields)
	if e = json.Unmarshal(bad, &p); e == nil {
		t.Fatal("i32 overflow")
	}
	expected := snap("p", "api-1234567890", 0, "", 0)
	roundTrip, _ := json.Marshal(snaps(expected))
	var got Snapshot
	if e = json.Unmarshal(roundTrip, &got); e != nil || !reflect.DeepEqual(got, snaps(expected)) {
		t.Fatal(got, e)
	}
}
func TestSourceClassEnumJSON(t *testing.T) {
	for _, raw := range []string{`"oom"`, `{"oom":null}`} {
		var c Class
		if e := json.Unmarshal([]byte(raw), &c); e != nil || c != Oom {
			t.Fatal(c, e)
		}
	}
	var c Class
	if e := json.Unmarshal([]byte(`"Oom"`), &c); e == nil {
		t.Fatal("unknown enum variant")
	}
}
