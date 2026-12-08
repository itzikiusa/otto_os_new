package events

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestAssistCorrelationEventWireCloneDecode(t *testing.T) {
	for _, source := range []Event{
		DbAssistSessionStarted{WorkspaceID: "w", ConnectionID: "c", AssistID: "a", SessionID: "s"},
		DbAssistUpdated{WorkspaceID: "w", ConnectionID: "c", AssistID: "a", SQL: "select 1", Note: "note"},
	} {
		legacy, err := json.Marshal(source)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(legacy), "client_request_id") {
			t.Fatal(string(legacy))
		}
		for _, value := range []string{"", "request-A", "request-B"} {
			var event Event
			switch base := source.(type) {
			case DbAssistSessionStarted:
				base.ClientRequestID = value
				event = base
			case DbAssistUpdated:
				base.ClientRequestID = value
				event = base
			}
			raw, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(event, event.Clone()) {
				t.Fatal("clone changed correlation", event)
			}
			decoded, err := DecodeEvent(raw)
			if err != nil {
				t.Fatal(string(raw), err)
			}
			roundtrip, err := json.Marshal(decoded)
			if err != nil || string(roundtrip) != string(raw) {
				t.Fatal(string(roundtrip), string(raw), err)
			}
			if value == "" && string(raw) != string(legacy) {
				t.Fatal("legacy wire changed", string(raw))
			}
			if value != "" && !strings.Contains(string(raw), `"client_request_id":"`+value+`"`) {
				t.Fatal(string(raw))
			}
		}
	}
}
