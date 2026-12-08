package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestBackgroundStateUsesBuiltinEventWithoutChangingOriginalCatalog(t *testing.T) {
	if len(Commands()) != 46 {
		t.Fatalf("original custom catalog changed: %d", len(Commands()))
	}
	found := false
	for _, event := range BuiltinEvents() {
		if event.Name == "otto://window-background-state" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing additive builtin background event")
	}
	reader := false
	for _, command := range BuiltinCommands() {
		if command.Name == "window_background_state" {
			reader = true
		}
	}
	if !reader {
		t.Fatal("missing additive primary-only initial snapshot builtin")
	}
}

type backgroundReader struct {
	BuiltinService
	calls int
}

func (r *backgroundReader) ReadWindowBackgroundState(_ context.Context, _ Caller) (WindowBackgroundState, error) {
	r.calls++
	return WindowBackgroundState{Visible: true, Revision: 7}, nil
}
func TestBackgroundSnapshotBuiltinAuthorizesPrimaryBeforeCallingReader(t *testing.T) {
	reader := &backgroundReader{}
	transport, frame := localFixture(t, Services{Builtins: reader})
	request := Request{Command: "window_background_state", Args: json.RawMessage(`{}`)}
	result, err := transport.Dispatch(context.Background(), frame, request)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var state WindowBackgroundState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	if !state.Visible || state.Revision != 7 || reader.calls != 1 {
		t.Fatalf("initial snapshot read failed: %s calls%d", raw, reader.calls)
	}
	for i, label := range []string{"w2", "otto-pane-main", "otto-bar", "otto-tray", "popout-1"} {
		id := uint64(i + 30)
		generation, err := transport.AttachView(id, View{Label: label, Origin: "wails://wails"})
		if err != nil {
			t.Fatal(err)
		}
		other := frame
		other.ViewID = id
		other.Generation = generation
		if _, err := transport.Dispatch(context.Background(), other, request); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("role%s read primary snapshot: %v", label, err)
		}
	}
	request.Args = json.RawMessage(`{"label":"main"}`)
	if _, err := transport.Dispatch(context.Background(), frame, request); err == nil {
		t.Fatal("reader accepted page-provided target")
	}
	if reader.calls != 1 {
		t.Fatalf("unauthorized reader entered native source: %d", reader.calls)
	}
}

func TestBackgroundStateTargetsOnlyCapturedPrimaryGeneration(t *testing.T) {
	transport, frame := localFixture(t, Services{})
	sink := &eventRecorder{}
	router := NewEventRouter(transport, sink)
	target := EventTarget{ViewID: frame.ViewID, Generation: frame.Generation}
	state := WindowBackgroundState{Visible: true, Occluded: false, BatteryConserve: true, Revision: 1}
	if err := router.WindowBackgroundState(context.Background(), target, state); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 || sink.events[0].target != target || sink.events[0].name != "otto://window-background-state" {
		t.Fatalf("bad targeted delivery: %#v", sink.events)
	}
	var wire map[string]any
	if err := json.Unmarshal(sink.events[0].payload, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["visible"] != true || wire["occluded"] != false || wire["batteryConserve"] != true || wire["revision"] != float64(1) || len(wire) != 4 {
		t.Fatalf("bad wire: %#v", wire)
	}
	transport.DetachView(frame.ViewID, frame.Generation)
	next, err := transport.AttachView(frame.ViewID, View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.WindowBackgroundState(context.Background(), target, state); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("stale generation accepted: %v", err)
	}
	if len(sink.events) != 1 {
		t.Fatal("stale captured target was retargeted to replacement document")
	}
	if err := router.WindowBackgroundState(context.Background(), EventTarget{frame.ViewID, next}, state); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 2 {
		t.Fatal("new generation missed initial snapshot")
	}
}

func TestBackgroundStateRejectsOtherRolesExternalOriginsAndCancelledDelivery(t *testing.T) {
	transport, frame := localFixture(t, Services{})
	sink := &eventRecorder{}
	router := NewEventRouter(transport, sink)
	state := WindowBackgroundState{Visible: true, Revision: 1}
	for i, label := range []string{"w2", "otto-pane-main", "otto-bar", "otto-tray", "popout-1", "room-1", "host-room-1"} {
		id := uint64(i + 10)
		generation, err := transport.AttachView(id, View{Label: label, Origin: "wails://wails"})
		if err != nil {
			if label == "room-1" && errors.Is(err, ErrUnauthorized) {
				continue
			}
			t.Fatal(err)
		}
		if err := router.WindowBackgroundState(context.Background(), EventTarget{id, generation}, state); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("role %s accepted: %v", label, err)
		}
	}
	transport.DetachView(frame.ViewID, frame.Generation)
	external, err := transport.AttachView(frame.ViewID, View{Label: "main", Origin: "https://example.test"})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("external origin attached to privileged transport: %v", err)
	}
	if err := router.WindowBackgroundState(context.Background(), EventTarget{frame.ViewID, external}, state); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("external main accepted: %v", err)
	}
	local, err := transport.AttachView(frame.ViewID, View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := router.WindowBackgroundState(ctx, EventTarget{frame.ViewID, local}, state); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled delivery accepted: %v", err)
	}
	if len(sink.events) != 0 {
		t.Fatalf("forbidden event reached sink: %#v", sink.events)
	}
}
