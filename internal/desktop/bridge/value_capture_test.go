package bridge

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Tauri InvokeBody::Json is a whole serde_json::Value before CommandItem
// performs exact-key lookup. Ignored members are not Serde IgnoredAny here.
func TestIndependentNativeWholeValueCaptureRejectsInvalidIgnoredJSON(t *testing.T) {
	for _, raw := range []string{
		`{"ignored":"\ud800"}`, `{"ignored":"\udc00"}`, `{"\ud800":"ignored"}`,
		`{"ignored":{"nested":["\ud800"]}}`, `{"ignored":"\ud800","ignored":"valid"}`,
		`{"ignored":1e9999}`, "{\"ignored\":\"" + string([]byte{0xff}) + "\"}",
		`{"ignored":` + strings.Repeat("[", 200) + `0` + strings.Repeat("]", 200) + `}`,
	} {
		var got NoArgs
		if e := decodeRequired([]byte(raw), &got); !errors.Is(e, ErrArguments) {
			t.Errorf("whole Value accepted %q: %v", raw, e)
		}
	}
	var got PopoutArgs
	err := decodeRequired([]byte(`{"ignored":"\ud800"}`), &got, "route")
	if err == nil || strings.Contains(err.Error(), "missing field") {
		t.Fatalf("field lookup happened before source Value capture: %v", err)
	}
}
func TestIndependentNativeWholeValueCaptureKeepsCompatibleArguments(t *testing.T) {
	var got PopoutArgs
	if e := decodeRequired([]byte(`{"route":"old","route":"agents","Route":false,"ignored":"\ud83d\ude00"}`), &got, "route"); e != nil || got.Route != "agents" {
		t.Fatalf("last canonical/exact lookup: %+v %v", got, e)
	}
	var empty NoArgs
	for _, raw := range []string{`{}`, `{"ordinary":{"ignored":[1,true,null,"😀"]}}`, `{"unknown":18446744073709551615}`} {
		if e := decodeRequired([]byte(raw), &empty); e != nil {
			t.Errorf("valid unknown Value rejected: %s %v", raw, e)
		}
	}
	var msg MessageArgs
	// Preserve opaque raw payloads and scalar/array forms after validation;
	// neither case projection nor capture traverses them as argument DTOs.
	for _, raw := range []string{`null`, `[1,2,"x"]`, `{"token":"lower","Token":"upper","n":18446744073709551615,"f":1.25}`} {
		if e := decodeRequired([]byte(`{"message":`+raw+`}`), &msg, "message"); e != nil {
			t.Fatal(e)
		}
		var v json.RawMessage = msg.Message
		if string(v) != raw {
			t.Errorf("opaque Value bytes altered: %s -> %s", raw, v)
		}
	}
	for _, raw := range []string{`[]`, `["agents"]`, `1`, `"text"`} {
		if decodeRequired([]byte(raw), &got, "route") == nil {
			t.Errorf("accepted nonobject command args %s", raw)
		}
	}
}
