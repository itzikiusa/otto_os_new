package events

import (
	"encoding/json"
	"testing"
)

func TestNativeControlChangedTypedMetadataRoundTrip(t *testing.T) {
	raw := []byte(`{"type":"session_control_changed","session_id":"existing-session","workspace_id":"existing-workspace","epoch":"9007199254740993","revision":"17"}`)
	e, e1 := DecodeEvent(raw)
	if e1 != nil {
		t.Fatal("missing typed native control invalidation:", e1)
	}
	if e.TypeName() != "session_control_changed" || e.IsStreaming() {
		t.Fatal("control invalidation must be a normal typed event, not native item/prompt streaming")
	}
	encoded, err := json.Marshal(e.Clone())
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || got["session_id"] != "existing-session" || got["workspace_id"] != "existing-workspace" || got["epoch"] != "9007199254740993" || got["revision"] != "17" {
		t.Fatal("control metadata identity/precision changed", string(encoded))
	}
}
func TestNativeControlChangedRejectsIncompleteOrLossyFields(t *testing.T) {
	for _, raw := range []string{
		`{"type":"session_control_changed","session_id":"s","workspace_id":"w","revision":"1"}`,
		`{"type":"session_control_changed","session_id":"s","workspace_id":"w","epoch":9007199254740993,"revision":"1"}`,
		`{"type":"session_control_changed","session_id":"s","workspace_id":"w","epoch":"1","revision":17}`,
	} {
		if _, e := DecodeEvent([]byte(raw)); e == nil {
			t.Fatal("lossy/missing control metadata accepted", raw)
		}
	}
}
func TestNativeControlChangedCannotRebroadcastSensitiveUnknownPayload(t *testing.T) {
	raw := []byte(`{"type":"session_control_changed","session_id":"s","workspace_id":"w","epoch":"1","revision":"1","question":"PRIVATE_QUESTION","answer":"PRIVATE_ANSWER","prompt":"PRIVATE_PROMPT"}`)
	e, err := DecodeEvent(raw)
	if err != nil {
		return
	} // Strict rejection is also safe.
	out, err := json.Marshal(e.Clone())
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"question", "answer", "prompt"} {
		if _, ok := got[key]; ok {
			t.Fatal("control invalidation rebroadcast sensitive payload", string(out))
		}
	}
}
