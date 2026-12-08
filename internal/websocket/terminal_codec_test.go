package websocket

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestTerminalFrameSourceDefaultsAndRepresentations(t *testing.T) {
	f, e := ParseClientFrame([]byte(`{"type":"input","data":"Aw=="}`))
	if e != nil || !f.(InputFrame).User {
		t.Fatal(f, e)
	}
	f, e = ParseClientFrame([]byte(`{"type":"input","data":"G1swOzBS","user":false}`))
	if e != nil || f.(InputFrame).User {
		t.Fatal(f, e)
	}
	f, e = ParseClientFrame([]byte(`{"type":"credit"}`))
	if e != nil || f.(CreditFrame).Window != 0 || f.(CreditFrame).BinarySnapshots {
		t.Fatal(f, e)
	}
	f, e = ParseClientFrame([]byte(`{"type":"credit","window":18446744073709551615,"binary_snapshots":true}`))
	if e != nil || f.(CreditFrame).Window != math.MaxUint64 || !f.(CreditFrame).BinarySnapshots {
		t.Fatal(f, e)
	}
	for _, raw := range []string{`{"type":"pause"}`, `{"type":"resume"}`, `{"type":"probe"}`, `{"type":"resync"}`, `{"type":"claim","cols":null,"rows":42}`, `{"type":"resize","cols":65535,"rows":0}`, `{"type":"scrollback","lines":18446744073709551615}`, `{"type":"ack","bytes":0}`, `{"type":"search","query":"hello"}`, `["pause"]`, `["input","Aw=="]`, `["resize",80,24]`, `["credit"]`, `["claim"]`, `["resync"]`} {
		if _, e := ParseClientFrame([]byte(raw)); e != nil {
			t.Fatalf("rejected %s: %v", raw, e)
		}
	}
	for _, raw := range []string{`{"type":"input","data":null}`, `{"type":"input","data":"Aw==","user":null}`, `{"type":"input","data":"Aw==","data":"Aw=="}`, `{"type":"resize","cols":65536,"rows":1}`, `{"type":"resize","cols":-1,"rows":1}`, `{"type":"resize","cols":1.0,"rows":1}`, `{"type":"scrollback"}`, `{"type":"ack"}`, `{"type":"credit","window":null}`, `{"type":"credit","window":1e3}`, `{"type":"unknown"}`, `{"type":"search","query":"\ud800"}`, `{"type":"pause","ignored":"\ud800"}`, `["pause",1]`, `["input"]`} {
		if _, e := ParseClientFrame([]byte(raw)); e == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
func TestTerminalSourceInputBase64Strict(t *testing.T) {
	for _, raw := range []string{"Aw==", "G1swOzBS", ""} {
		if _, e := decodeInput(raw); e != nil {
			t.Fatal(raw, e)
		}
	}
	for _, raw := range []string{"Aw", "A w==", "\rAw==\n", "Ax==", "Aw==="} {
		if _, e := decodeInput(raw); e == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}
func TestTerminalSnapshotWireAndHistoryDepth(t *testing.T) {
	for _, binary := range []bool{false, true} {
		snapshot := buildSnapshot([]byte("\x1b[31mscreen"), 9, binary)
		if snapshot.Binary != binary || !bytes.Equal(snapshot.Data, []byte("\x1b[31mscreen")) {
			t.Fatal(snapshot)
		}
		var o map[string]any
		if e := json.Unmarshal([]byte(snapshot.Header()), &o); e != nil {
			t.Fatal(e)
		}
		if o["type"] != "scrollback" || o["epoch"] != float64(9) {
			t.Fatal(o)
		}
		if binary {
			if o["binary"] != true || o["len"] != float64(11) {
				t.Fatal(o)
			}
		} else if o["data"] != "G1szMW1zY3JlZW4=" {
			t.Fatal(o)
		}
	}
	if buildSnapshot(nil, 0, true).Binary {
		t.Fatal("empty binary snapshot should be JSON")
	}
	for _, v := range []uint64{0, 4001, math.MaxUint64} {
		if requestedHistory(v) != 4000 {
			t.Fatal(v)
		}
	}
	if requestedHistory(2000) != 2000 {
		t.Fatal("embed history ignored")
	}
	for _, view := range []string{"1", "true"} {
		if !viewOnly(view) {
			t.Fatal(view)
		}
	}
	for _, view := range []string{"TRUE", "True", "yes", "0", ""} {
		if viewOnly(view) {
			t.Fatal(view)
		}
	}
	if resumeOnAttach(false, false) || resumeOnAttach(true, true) || !resumeOnAttach(true, false) {
		t.Fatal("resume-on-attach changed")
	}
	if wakesOnInput(true, false, false) || wakesOnInput(false, true, false) || wakesOnInput(true, true, true) || !wakesOnInput(true, true, false) {
		t.Fatal("wake input changed")
	}
	raw := searchResultFrame("a\t\x07", []SearchMatch{{Line: 3, Text: "tab\tbell\x07backspace\b"}})
	if !json.Valid([]byte(raw)) || !strings.Contains(raw, `\u0007`) {
		t.Fatal(raw)
	}
}

// form_urlencoded 1.2.2 tolerates malformed escapes in unknown fields and
// treats semicolons as value bytes; serde rejects duplicate known fields.
func TestAttachQuerySourceFormDecoding(t *testing.T) {
	for _, tt := range []struct {
		raw         string
		view, valid bool
	}{{"view=%31", true, true}, {"v%69ew=true", true, true}, {"unknown=%broken&view=1", true, true}, {"view=1;other=x", false, true}, {"view=%FF", false, true}, {"view=TRUE", false, true}, {"view=1&view=1", false, false}, {"view=1&v%69ew=", false, false}, {"unknown=1&unknown=2", false, true}} {
		v, e := attachViewOnly(tt.raw)
		if (e == nil) != tt.valid || v != tt.view {
			t.Fatalf("%q got %v %v", tt.raw, v, e)
		}
	}
}
