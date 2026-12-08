package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSourceNestedWireShapesAndRequiredFields(t *testing.T) {
	raw, err := json.Marshal(DaemonReport{AppVersion: "1", Detail: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"healthy":false,"installed":false,"daemon_version":null,"app_version":"1","detail":"ready"}` {
		t.Fatalf("serde daemon fields drift: %s", raw)
	}
	raw, err = json.Marshal(PaneState{Host: "main", Child: "otto-pane-main", Mode: Side})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"alwaysOnTop":false`) {
		t.Fatalf("pane state camelCase lost: %s", raw)
	}
	for _, input := range []string{`{"x":0,"y":0,"width":20}`, `{"x":0,"y":0,"width":20,"height":null}`, `{"x":0,"y":0,"width":20,"height":20,"extra":1}`} {
		var bounds Bounds
		if json.Unmarshal([]byte(input), &bounds) == nil {
			t.Errorf("source Bounds deny_unknown_fields/required fields lost: %s", input)
		}
	}
	var credential RoomCredential
	if err := json.Unmarshal([]byte(`{"room_id":"r","member_id":"m","token":"t","source-compatible-extra":true}`), &credential); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"roomId":"r","memberId":"m","token":"t"}`), &credential); err == nil {
		t.Fatal("accepted camelCase nested credential instead of source snake_case")
	}
}

type errorWindows struct{ err error }

func (w errorWindows) WindowsRegistry(context.Context) ([]string, error) { return nil, w.err }
func TestServiceFailureIsPreservedAndUnknownArgumentsRemainCompatible(t *testing.T) {
	wanted := errors.New("Pane host is closed")
	transport, frame := localFixture(t, Services{Windows: errorWindows{wanted}})
	_, err := transport.Dispatch(context.Background(), frame, Request{Command: "windows_registry"})
	if err != wanted {
		t.Fatalf("service error replaced: %v", err)
	}
	registry := NewWindowRegistry()
	if err := registry.Replace(nil); err != nil {
		t.Fatal(err)
	}
	transport, frame = localFixture(t, Services{Windows: registry})
	raw, err := transport.Dispatch(context.Background(), frame, Request{Command: "windows_registry", Args: json.RawMessage(`{"extra":"allowed by Tauri"}`)})
	if err != nil || string(raw) != "[]" {
		t.Fatalf("empty vec/unknown command args: %s %v", raw, err)
	}
}
func TestSourcePaneRelayValidation(t *testing.T) {
	for _, sample := range []struct {
		raw   string
		guest bool
		valid bool
	}{
		{`{"ns":"otto-side","type":"ready","route":"agents/abc"}`, true, true},
		{`{"ns":"otto-side","type":"navigate","route":"settings/general"}`, false, true},
		{`{"ns":"otto-side","type":"navigate","route":"room/id"}`, false, false},
		{`{"ns":"otto-side","type":"key","action":"next","index":10000}`, true, true},
		{`{"ns":"otto-side","type":"key","action":"next","index":10001}`, true, false},
		{`{"ns":"otto-side","type":"key","action":"next","index":1.0}`, true, false},
		{`{"ns":"otto-side","type":"commands","list":[{"id":"a","title":"A","detail":null}]}`, true, false},
		{`{"ns":"otto-side","type":"host","primary":"main","padTraffic":false}`, false, true},
		{`{"ns":"foreign","type":"close"}`, true, false},
		{`{"ns":"otto-side","type":"navigate","route":"agents"}`, true, false},
	} {
		if got := relayOK(json.RawMessage(sample.raw), sample.guest); got != sample.valid {
			t.Errorf("relay validation %s: %v", sample.raw, got)
		}
	}
}

type stubClearBrowser struct {
	BrowserService
	cleared int
}

func (s *stubClearBrowser) BrowserClearData(context.Context, Caller) error {
	s.cleared++
	return nil
}

func TestBrowserClearDataDispatchOn9280f2d0(t *testing.T) {
	br := &stubClearBrowser{}
	transport, frame := localFixture(t, Services{Browser: br})
	if _, err := transport.Dispatch(context.Background(), frame, Request{Command: "browser_clear_data"}); err != nil {
		t.Fatalf("browser_clear_data failed: %v", err)
	}
	if br.cleared != 1 {
		t.Fatalf("browser_clear_data calls = %d, want 1", br.cleared)
	}
}
