package websocket

import (
	"encoding/json"
	"otto/internal/events"
	"sync/atomic"
	"testing"
)

type countedCloneEvent struct{ clones *atomic.Int32 }

func (e countedCloneEvent) TypeName() string    { return "foreign_fixture" }
func (e countedCloneEvent) IsStreaming() bool   { return true }
func (e countedCloneEvent) Clone() events.Event { e.clones.Add(1); return e }
func (e countedCloneEvent) MarshalJSON() ([]byte, error) {
	return []byte(`{"type":"foreign_fixture"}`), nil
}
func TestFramePolicyBorrowAvoidsPayloadClone(t *testing.T) {
	var clones atomic.Int32
	frame := events.NewFrame(countedCloneEvent{&clones})
	before := clones.Load()
	for i := 0; i < 100; i++ {
		if _, ok := frameScope(frame); ok {
			t.Fatal("foreign variant authorized")
		}
	}
	if clones.Load() != before {
		t.Fatal("policy cloned shared payload")
	}
}
func TestFrameInspectionPreservesExistingCopyIsolation(t *testing.T) {
	frame := events.NewFrame(events.TranscriptAppended{WorkspaceID: "w", SessionID: "s", Turns: []json.RawMessage{json.RawMessage(`{"text":"private"}`)}})
	s, ok := frameScope(frame)
	if !ok || s.workspace != "w" || s.session != "s" {
		t.Fatal(s, ok)
	}
	copy := frame.Event().(events.TranscriptAppended)
	copy.Turns[0][0] = 'x'
	frame.Inspect(func(e events.Event) {
		if string(e.(events.TranscriptAppended).Turns[0]) != `{"text":"private"}` {
			t.Fatal("Event() leaked mutable ownership")
		}
	})
}
