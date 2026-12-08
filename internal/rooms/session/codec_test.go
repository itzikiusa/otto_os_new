package session

import (
	"encoding/json"
	"testing"
)

func TestRoomActionsRejectSpoofedIdentityAndUnknownCommands(t *testing.T) {
	for _, raw := range []string{`{"type":"chat","text":"hello","nonce":"n","member_id":"spoofed"}`, `{"type":"native_input","data":"eA=="}`} {
		if _, err := DecodeAction([]byte(raw)); err == nil {
			t.Fatal("unrecognized identity/command accepted")
		}
	}
}
func TestActionTypedWireShapesAndSourceScalarKinds(t *testing.T) {
	cases := []struct{ raw, kind string }{{`{"type":"heartbeat"}`, "heartbeat"}, {`{"type":"chat","text":"x","nonce":"n"}`, "chat"}, {`["chat","x","n"]`, "chat"}, {`{"type":"grant_control","member_id":"m"}`, "grant_control"}, {`{"type":"admit","member_id":"m","role":"editor"}`, "admit"}, {`{"type":"annotation","source_id":"p","source_generation":1,"clear_epoch":0,"grant_epoch":1,"tool":"pen","points":[{"x":1,"y":0.5}]}`, "annotation"}, {`{"type":"signal","to":"m","generation":1,"media":{"x":1.0}}`, "signal"}}
	for _, tt := range cases {
		var a Action
		if err := json.Unmarshal([]byte(tt.raw), &a); err != nil || a.Type != tt.kind {
			t.Fatal("valid source action", err)
		}
	}
	for _, raw := range []string{`{"type":"chat","text":"x","nonce":"n","nonce":"duplicate"}`, `{"type":"grant_control"}`, `{"type":"admit","member_id":"m","role":"admin"}`, `{"type":"audio_applied","epoch":1.0}`, `{"type":"start_present","title":"x","width":4294967296,"height":1}`, `{"type":"heartbeat","unknown":"\ud800"}`} {
		if _, err := DecodeAction([]byte(raw)); err == nil {
			t.Fatal("invalid typed action accepted")
		}
	}
}

func TestSnapshotNoticeOwnsAllMutableProjectionFields(t *testing.T) {
	r := NewRegistry()
	h := createHost(t, r, "s")
	room, err := r.Get(h.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := room.Snapshot(h.MemberID)
	if err != nil {
		t.Fatal(err)
	}
	sub := room.Subscribe()
	defer sub.Close()
	room.event(nil, Event{Type: "snapshot", Room: &snapshot})
	*snapshot.SessionTitle = "changed"
	(*snapshot.Members)[0].Name = "changed"
	notice, err := sub.TryRecv()
	if err != nil || notice.Event.Room == nil || *notice.Event.Room.SessionTitle == "changed" || (*notice.Event.Room.Members)[0].Name == "changed" {
		t.Fatal("notice retained mutable snapshot", err)
	}
}
