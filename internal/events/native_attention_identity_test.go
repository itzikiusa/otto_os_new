package events

import (
	"encoding/json"
	"testing"
)

func TestNativeAttentionOptionalIdentityPreservesLegacyPTYWire(t *testing.T) {
	old := SessionAttention{SessionID: "s", WorkspaceID: "w", Reason: "turn_end"}
	raw, e := json.Marshal(old)
	if e != nil {
		t.Fatal(e)
	}
	var got map[string]json.RawMessage
	if e = json.Unmarshal(raw, &got); e != nil {
		t.Fatal(e)
	}
	if len(got) != 4 {
		t.Fatal("legacy PTY event grew native fields", string(raw))
	}
	for _, key := range []string{"notice_id", "epoch", "revision"} {
		if _, present := got[key]; present {
			t.Fatal("legacy PTY field was not omitted", key)
		}
	}
}
func TestNativeAttentionIdentityAndOriginalOrderRoundTrip(t *testing.T) {
	input := []byte(`{"type":"session_attention","session_id":"s","workspace_id":"w","reason":"question","notice_id":"native-opaque","epoch":"4","revision":"9007199254740993"}`)
	e, err := DecodeEvent(input)
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(e.Clone())
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got["notice_id"] != "native-opaque" || got["epoch"] != "4" || got["revision"] != "9007199254740993" || len(got) != 7 {
		t.Fatal("native replay identity/order lost or rounded", string(out))
	}
}
