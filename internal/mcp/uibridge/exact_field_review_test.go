package uibridge

import (
	"testing"
)

func TestIndependentUIBridgeSourceCaseSensitiveFieldsAndTag(t *testing.T) {
	for _, tc := range []struct{ raw, typ, route, client string }{{`{"type":"presence","route":"agents","Route":"settings"}`, "presence", "agents", ""}, {`{"type":"hello","client_id":"c","window_id":"w","pane":"main","Type":"presence"}`, "hello", "", "c"}, {`{"type":"hello","client_id":"c","Client_id":"other","window_id":"w","pane":"main"}`, "hello", "", "c"}, {`{"type":"presence","Type":1,"Route":false}`, "presence", "", ""}} {
		f := ParseClientFrame(tc.raw)
		if f == nil || f.Type != tc.typ || f.Route != tc.route || f.ClientID != tc.client {
			t.Errorf("source ignores unknown casing without overriding known fields: %s => %+v", tc.raw, f)
		}
	}
}
func TestIndependentUIBridgeSourceIgnoresUnknownCaseCapabilities(t *testing.T) {
	f := ParseClientFrame(`{"type":"hello","client_id":"c","window_id":"w","pane":"main","capabilities":[],"Capabilities":["db_run_query"]}`)
	if f == nil || len(f.Capabilities) != 0 {
		t.Fatal("unknown casing changed advertised capabilities", f)
	}
	f = ParseClientFrame(`{"type":"hello","client_id":"c","window_id":"w","pane":"main","Capabilities":false}`)
	if f == nil || len(f.Capabilities) != 0 {
		t.Fatal("unknown wrongly typed casing must remain ignored", f)
	}
}
func TestIndependentUIBridgeSourcePaneEnumMaterialization(t *testing.T) {
	f := ParseClientFrame(`{"type":"hello","client_id":"c","window_id":"w","pane":{"main":null}}`)
	if f == nil || f.Pane != Main {
		t.Fatal("source unit enum map must normalize through typed visitor", f)
	}
}
