package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

type recordedEvent struct {
	target  EventTarget
	name    string
	payload json.RawMessage
}
type eventRecorder struct{ events []recordedEvent }

func (r *eventRecorder) Deliver(_ context.Context, target EventTarget, name string, payload json.RawMessage) error {
	r.events = append(r.events, recordedEvent{target, name, append(json.RawMessage{}, payload...)})
	return nil
}
func TestEventTargetsNeverBroadcastOwnerPayloads(t *testing.T) {
	transport, main := localFixture(t, Services{})
	for id, label := range map[uint64]string{2: "w2", 3: "otto-pane-main", 4: "otto-bar", 5: "otto-tray"} {
		if _, err := transport.AttachView(id, View{Label: label, Origin: "wails://wails"}); err != nil {
			t.Fatal(err)
		}
	}
	sink := &eventRecorder{}
	events := NewEventRouter(transport, sink)
	if err := events.SetPaneOwner("main", "otto-pane-main"); err != nil {
		t.Fatal(err)
	}
	if err := events.Menu(context.Background(), "otto-pane-main", "select-all"); err != nil {
		t.Fatal(err)
	}
	if err := events.BrowserURL(context.Background(), "w2", "tab-1", "https://example.com/"); err != nil {
		t.Fatal(err)
	}
	if err := events.BarShown(context.Background(), 640, 100); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 3 {
		t.Fatalf("owner events broadcast: %#v", sink.events)
	}
	for i, id := range []uint64{main.ViewID, 2, 4} {
		if sink.events[i].target.ViewID != id {
			t.Fatalf("event %d wrong native target: %#v", i, sink.events[i])
		}
	}
	if string(sink.events[1].payload) != `["tab-1","https://example.com/"]` {
		t.Fatalf("browser tuple lost: %s", sink.events[1].payload)
	}
	if err := events.DaemonState(context.Background(), DaemonReport{AppVersion: "test"}); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 8 {
		t.Fatalf("daemon state should reach each of five local views: %d", len(sink.events))
	}
}
func TestNativeEventCallerCannotClaimOtherPaneAndStaleDeliveryIsRejected(t *testing.T) {
	transport, frame := localFixture(t, Services{})
	childGen, err := transport.AttachView(2, View{Label: "otto-pane-main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	otherGen, err := transport.AttachView(3, View{Label: "w2", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	sink := &eventRecorder{}
	events := NewEventRouter(transport, sink)
	if err := events.SetPaneOwner("main", "otto-pane-main"); err != nil {
		t.Fatal(err)
	}
	other := frame
	other.ViewID = 3
	other.Generation = otherGen
	caller, err := transport.caller(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := events.PaneToHost(context.Background(), caller, json.RawMessage(`{"ns":"otto-side","type":"close"}`)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("unrelated host controlled pane: %v", err)
	}
	child := frame
	child.ViewID = 2
	child.Generation = childGen
	guest, err := transport.caller(child)
	if err != nil {
		t.Fatal(err)
	}
	if err := events.PaneToHost(context.Background(), guest, json.RawMessage(`{"ns":"otto-side","type":"close"}`)); err != nil {
		t.Fatal(err)
	}
	transport.DetachView(2, childGen)
	if err := events.PaneToHost(context.Background(), guest, json.RawMessage(`{"ns":"otto-side","type":"close"}`)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("destroyed caller sent event: %v", err)
	}
	if got := []uint64{sink.events[0].target.ViewID}; !reflect.DeepEqual(got, []uint64{1}) {
		t.Fatal(got)
	}
}

func TestCompanionMenuFocusesOwnedGuestBeforeForwardingMenu(t *testing.T) {
	transport, _ := localFixture(t, Services{})
	if _, err := transport.AttachView(2, View{Label: "otto-pane-main", Origin: "wails://wails"}); err != nil {
		t.Fatal(err)
	}
	sink := &eventRecorder{}
	events := NewEventRouter(transport, sink)
	if err := events.SetPaneOwner("main", "otto-pane-main"); err != nil {
		t.Fatal(err)
	}
	if err := events.Menu(context.Background(), "otto-pane-window-main", "select-all"); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 2 || sink.events[0].name != "otto://pane-to-host" || sink.events[1].name != "otto://menu" {
		t.Fatalf("missing native companion focus handoff before menu: %#v", sink.events)
	}
	if string(sink.events[0].payload) != `{"ns":"otto-side","type":"focus"}` {
		t.Fatalf("focus handoff payload: %s", sink.events[0].payload)
	}
}
