package model

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestEventSourceDefaultsAndRequired(t *testing.T) {
	var e Event
	if err := json.Unmarshal([]byte(`{"workspace_id":"w","session_id":"s","provider":"p","kind":"completion"}`), &e); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"ts"`) || strings.Contains(string(b), `"origin"`) || !strings.Contains(string(b), `"input_tokens":0`) {
		t.Fatal(string(b))
	}
	for _, raw := range []string{`{}`, `{"workspace_id":"w","session_id":"s","provider":"p","kind":"k","input_tokens":-1}`, `{"workspace_id":"w","session_id":"s","provider":"p","kind":"k","cost_usd":null}`, `{"workspace_id":"w","session_id":"s","provider":"p","kind":"k","origin":"\ud800"}`, `{"workspace_id":"w","workspace_id":"x","session_id":"s","provider":"p","kind":"k"}`} {
		if err = json.Unmarshal([]byte(raw), &e); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}
func TestEventUint64PrecisionAndSourceNonfiniteSerialization(t *testing.T) {
	e := Event{WorkspaceID: "w", SessionID: "s", Provider: "p", Kind: "k", InputTokens: math.MaxUint64, CostUSD: math.NaN()}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"input_tokens":18446744073709551615`) || !strings.Contains(string(b), `"cost_usd":null`) {
		t.Fatal(string(b))
	}
	if err = json.Unmarshal(b, &e); err == nil {
		t.Fatal("source f64 deserialize must reject null even though nonfinite serialize writes null")
	}
}
func TestDurableEventFlattenAndUnknownMapDuplicateSource(t *testing.T) {
	d := DurableEvent{EventID: "id", Event: Event{WorkspaceID: "w", SessionID: "s", Provider: "p", Kind: "k"}}
	b, e := json.Marshal(d)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(b), `"event"`) || !strings.Contains(string(b), `"event_id":"id"`) {
		t.Fatal(string(b))
	}
	var decoded DurableEvent
	if e = json.Unmarshal(b, &decoded); e != nil || decoded.EventID != "id" || decoded.Event.SessionID != "s" {
		t.Fatal(decoded, e)
	}
}

func TestEventCostUsesSourceJSONFloatArithmetic(t *testing.T) {
	var e Event
	if err := json.Unmarshal([]byte(`{"workspace_id":"w","session_id":"s","provider":"p","kind":"k","cost_usd":1000000000000000.1}`), &e); err != nil {
		t.Fatal(err)
	}
	// Pinned serde_json (without float_roundtrip) rounds the accumulated
	// significand10000000000000001 to f64 before applying its decimal exponent.
	if got := math.Float64bits(e.CostUSD); got != 0x430c6bf526340000 {
		t.Fatalf("source JSON f64 bits=%x want430c6bf526340000", got)
	}
}

func TestEventSourceFloatSerializationThresholds(t *testing.T) {
	for _, tc := range []struct {
		value float64
		want  string
	}{{1e-6, `"cost_usd":1e-6`}, {1e16, `"cost_usd":1e+16`}} {
		b, e := json.Marshal(Event{CostUSD: tc.value})
		if e != nil || !strings.Contains(string(b), tc.want) {
			t.Fatal(string(b), e, tc.want)
		}
	}
}

func TestDurableFlattenUsesStrictContentAndRejectsSequence(t *testing.T) {
	for _, raw := range []string{`["id",null,"w","s","p","","k"]`, `{"event_id":"id","workspace_id":"w","session_id":"s","provider":"p","kind":"k","unknown":"\ud800"}`} {
		var d DurableEvent
		if err := json.Unmarshal([]byte(raw), &d); err == nil {
			t.Fatal("flatten accepted source-invalid content", raw)
		}
	}
	var e Event
	if err := json.Unmarshal([]byte(`{"workspace_id":"w","session_id":"s","provider":"p","kind":"k","unknown":"\ud800"}`), &e); err != nil {
		t.Fatal("ordinary event ignored field must retain source IgnoredAny tolerance", err)
	}
}

// Raw source from_str must report an already-seen struct key before scanning
// the malformed duplicate value. encoding/json's outer precheck cannot do this.
func TestSourceRawEventDuplicatePrecedesMalformedTail(t *testing.T) {
	_, err := DecodeEvent([]byte(`{"workspace_id":"w","workspace_id":!}`))
	if err == nil || !strings.Contains(err.Error(), `duplicate field`) {
		t.Fatal(err)
	}
	_, err = DecodeDurableEvent([]byte(`{"event_id":"one","event_id":!}`))
	if err == nil || !strings.Contains(err.Error(), `duplicate field`) {
		t.Fatal(err)
	}
}

func TestSourceEventFloatVisitorRejectsContainerBeforeMalformedContents(t *testing.T) {
	_, err := DecodeEvent([]byte(`{"cost_usd":{"bad":!}}`))
	if err == nil || !strings.Contains(err.Error(), "expected f64") {
		t.Fatal(err)
	}
}
