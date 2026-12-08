package serdejson

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestProjectUnitEnumsPreservesAbsentNullAndOpaqueFields(t *testing.T) {
	fields := map[string]json.RawMessage{"mode": json.RawMessage(`{"orchestrator":null}`), "optional": json.RawMessage(` null `), "params": json.RawMessage(`{"mode":{"outward":null},"N":18446744073709551615}`), "unknown": json.RawMessage(`{"Token":1,"token":2}`)}
	before := map[string][]byte{}
	for k, v := range fields {
		before[k] = append([]byte{}, v...)
	}
	schema := Schema{Fields: []Field{{Name: "mode", Kind: Enum, Variants: []string{"fan_out", "orchestrator"}}, {Name: "optional", Kind: Enum, Nullable: true, Variants: []string{"x"}}, {Name: "absent", Kind: Enum, Variants: []string{"x"}}, {Name: "params", Kind: Value}}}
	if e := ProjectUnitEnums(fields, schema); e != nil {
		t.Fatal(e)
	}
	if string(fields["mode"]) != `"orchestrator"` {
		t.Fatal(string(fields["mode"]))
	}
	for _, key := range []string{"optional", "params", "unknown"} {
		if !bytes.Equal(fields[key], before[key]) {
			t.Fatal("opaque/null altered", key)
		}
	}
	if _, ok := fields["absent"]; ok {
		t.Fatal("default inserted")
	}
	if e := ProjectUnitEnums(nil, schema); e != nil {
		t.Fatal(e)
	}
}
func TestProjectUnitEnumsDoesNotDefaultInvalidKnownEnum(t *testing.T) {
	fields := map[string]json.RawMessage{"mode": json.RawMessage(`{"unknown":null}`)}
	if ProjectUnitEnums(fields, Schema{Fields: []Field{{Name: "mode", Kind: Enum, Variants: []string{"ok"}}}}) == nil {
		t.Fatal("invalid enum defaulted")
	}
}
