package session

import (
	"encoding/json"
	"testing"
	"time"

	"otto/internal/rooms/capability"
)

func TestSourceAdmissionErrorsAndHostFloorAreExact(t *testing.T) {
	r := NewRegistry()
	h := createHost(t, r, "s")
	g := joinGuest(t, r, h, Viewer)
	if err := r.Admit(h.RoomID, h.MemberID, g.MemberID, Editor); err == nil || err.Error() != "forbidden: Admission cannot exceed invitation access" {
		t.Fatalf("source admission reason: %v", err)
	}
	if err := r.Admit(h.RoomID, h.MemberID, g.MemberID, Viewer); err != nil {
		t.Fatal(err)
	}
	other := joinGuest(t, r, h, Viewer)
	if err := r.Admit(h.RoomID, g.MemberID, other.MemberID, Viewer); err == nil || err.Error() != "forbidden: Only the host can do that" {
		t.Fatalf("source host reason: %v", err)
	}
}

func TestSourceWithdrawMediaTouchesOnlyDepartingSources(t *testing.T) {
	r := NewRegistry()
	h := createHost(t, r, "s")
	g := joinGuest(t, r, h, Editor)
	room, err := r.Get(h.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	room.mu.Lock()
	room.presentations = []Presentation{{ID: "departing", MemberID: g.MemberID}, {ID: "remaining", MemberID: h.MemberID}}
	room.grants = []Grant{{SourceID: "departing", MemberID: h.MemberID}, {SourceID: "remaining", MemberID: g.MemberID, Allowed: true, Requested: true, Epoch: 1}, {SourceID: "orphan", MemberID: h.MemberID, Epoch: 1}}
	room.marks = []Annotation{{SourceID: "departing", MemberID: h.MemberID}, {SourceID: "remaining", MemberID: g.MemberID}, {SourceID: "orphan", MemberID: h.MemberID}}
	room.withdrawMedia(g.MemberID)
	if len(room.presentations) != 1 || room.presentations[0].ID != "remaining" || len(room.marks) != 1 || room.marks[0].SourceID != "orphan" || len(room.grants) != 2 || room.grants[0].Allowed || room.grants[0].Requested || room.grants[0].Epoch != 2 {
		t.Fatal("withdrawal cleaned unrelated source or failed to revoke member grant")
	}
	room.mu.Unlock()
}

func TestSourcePointJSONRetainsF64Kind(t *testing.T) {
	raw, err := json.Marshal(Point{X: 1, Y: 0})
	if err != nil || string(raw) != `{"x":1.0,"y":0.0}` {
		t.Fatalf("source point serialization: %s %v", raw, err)
	}
}

func TestRoomNoticeCapacityStateSentinelAndLagAreIndependentFromGames(t *testing.T) {
	r := NewRegistry()
	h := createHost(t, r, "s")
	room, err := r.Get(h.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	sub := room.Subscribe()
	defer sub.Close()
	for range 129 {
		room.changed()
	}
	if _, err := sub.TryRecv(); err == nil {
		t.Fatal("source128 capacity did not lag")
	}
	notice, err := sub.TryRecv()
	if err != nil || !notice.State || notice.Event.Type != "" {
		t.Fatal("state notice must be an empty sentinel", err)
	}
	// A same-length random string is well-formed but grants no authority.
	token, _, err := capability.Issue()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Authenticate(h.RoomID, token); err == nil {
		t.Fatal("unguessable capability was bypassed")
	}
}

func TestRegistryRoomTTLIsIndependentFromDisconnectedCredentialExpiry(t *testing.T) {
	now := time.Now()
	reg := NewRegistry(Options{Now: func() time.Time { return now }})
	host := createHost(t, reg, "ttl-control")
	r, e := reg.Get(host.RoomID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Connect(host.MemberID); e != nil {
		t.Fatal(e)
	}
	now = now.Add(RoomTTL - time.Nanosecond)
	if member, e := reg.Authenticate(host.RoomID, host.Token); e != nil || member != host.MemberID {
		t.Fatal("connected credential expired before room boundary", e)
	}
	now = now.Add(time.Nanosecond)
	if _, e = reg.Authenticate(host.RoomID, host.Token); e == nil {
		t.Fatal("room lifetime equality accepted")
	}
}
