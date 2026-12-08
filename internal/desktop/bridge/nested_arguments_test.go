package bridge

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Pinned panes.rs Mode/Bounds and host_rooms.rs RoomCredential derive Deserialize.
// Tauri CommandItem first extracts an exact key from a serde_json::Value;
// nested Serde structs accept positional sequences, unlike command args.
func TestIndependentSourceNestedStructSequences(t *testing.T) {
	for _, raw := range []string{`{"x":1,"y":2,"width":3,"height":4}`, `[1,2,3,4]`, `{"x":0,"x":1,"y":2,"width":3,"height":4}`} {
		var got Bounds
		if e := json.Unmarshal([]byte(raw), &got); e != nil || got != (Bounds{1, 2, 3, 4}) {
			t.Errorf("Bounds %s: %+v %v", raw, got, e)
		}
	}
	for _, raw := range []string{`{"room_id":"r","member_id":"m","token":"t"}`, `["r","m","t"]`, `{"room_id":"r","member_id":"m","token":"old","token":"t","Token":false,"unknown":{}}`} {
		var got RoomCredential
		if e := json.Unmarshal([]byte(raw), &got); e != nil || got != (RoomCredential{"r", "m", "t"}) {
			t.Errorf("Credential %s: %+v %v", raw, got, e)
		}
	}
	for _, raw := range []string{`[1,2,3]`, `[1,2,3,4,5]`, `[1,2,3,null]`, `[1,2,3,"4"]`, `null`, `0`, `{}`, `{"x":1,"y":2,"width":3,"height":4,"X":0}`} {
		var got Bounds
		if json.Unmarshal([]byte(raw), &got) == nil {
			t.Errorf("Bounds accepted %s", raw)
		}
	}
	for _, raw := range []string{`["r","m"]`, `["r","m","t","extra"]`, `["r","m",null]`, `["r","m",1]`, `null`, `{}`, `{"room_id":"r","member_id":"m","Token":"t"}`, `{"room_id":"r","member_id":"m","token":"t","ignored":"\ud800"}`} {
		var got RoomCredential
		if json.Unmarshal([]byte(raw), &got) == nil {
			t.Errorf("Credential accepted %s", raw)
		}
	}
}
func TestIndependentSourceNestedUnitEnum(t *testing.T) {
	for _, name := range []string{"attached", "side", "primary"} {
		for _, raw := range []string{`"` + name + `"`, `{"` + name + `":null}`} {
			var got PaneMode
			if e := json.Unmarshal([]byte(raw), &got); e != nil || string(got) != name {
				t.Errorf("Mode %s: %s %v", raw, got, e)
			}
		}
	}
	for _, raw := range []string{`null`, `[]`, `{}`, `{"side":true}`, `{"side":null,"primary":null}`, `"SIDE"`} {
		var got PaneMode
		if json.Unmarshal([]byte(raw), &got) == nil {
			t.Errorf("Mode accepted %s", raw)
		}
	}
}
func TestIndependentNestedArgumentsKeepCommandObjectsAndOpaqueValues(t *testing.T) {
	var pop PaneOpenArgs
	// Top-level remains keyed command args; nested bounds is a Serde struct.
	if e := decodeRequired([]byte(`{"route":"agents","bounds":[1,2,3,4]}`), &pop, "route", "bounds"); e != nil || pop.Bounds != (Bounds{1, 2, 3, 4}) {
		t.Fatalf("command nested Bounds: %+v %v", pop, e)
	}
	if decodeRequired([]byte(`["agents",[1,2,3,4]]`), &pop, "route", "bounds") == nil {
		t.Fatal("top-level command accepted sequence")
	}
	var msg MessageArgs
	raw := []byte(`{"message":{"Token":"opaque","token":"kept","array":[1,2]}}`)
	if e := decodeRequired(raw, &msg, "message"); e != nil {
		t.Fatal(e)
	}
	var got, want any
	json.Unmarshal(msg.Message, &got)
	json.Unmarshal([]byte(`{"Token":"opaque","token":"kept","array":[1,2]}`), &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatal("opaque message altered")
	}
}
