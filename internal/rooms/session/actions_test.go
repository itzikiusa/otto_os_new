package session

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"otto/internal/rooms/capability"
)

func admittedRoom(t *testing.T) (*Registry, *Room, Credential, Credential) {
	t.Helper()
	r := NewRegistry()
	h := createHost(t, r, "s")
	g := joinGuest(t, r, h, Editor)
	if err := r.Admit(h.RoomID, h.MemberID, g.MemberID, Editor); err != nil {
		t.Fatal(err)
	}
	room, err := r.Get(h.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []Credential{h, g} {
		if _, err := room.Connect(c.MemberID); err != nil {
			t.Fatal(err)
		}
	}
	return r, room, h, g
}
func apply(t *testing.T, r *Room, actor string, a Action) Effect {
	t.Helper()
	effect, err := r.Apply(actor, a)
	if err != nil {
		t.Fatal(err)
	}
	return effect
}

func TestChatAttributedBoundedAndRetriesDeduplicate(t *testing.T) {
	_, r, _, g := admittedRoom(t)
	a := Action{Type: "chat", Text: "hello", Nonce: "retry"}
	apply(t, r, g.MemberID, a)
	apply(t, r, g.MemberID, a)
	if len(r.messages) != 1 || r.messages[0].MemberID != g.MemberID || r.messages[0].Name != "Guest" {
		t.Fatal("chat identity/dedup")
	}
	if _, err := r.Apply(g.MemberID, Action{Type: "chat", Text: strings.Repeat("🔥", 1025), Nonce: "big"}); err == nil {
		t.Fatal("UTF8 byte cap")
	}
	for n := 0; n < 9; n++ {
		apply(t, r, g.MemberID, Action{Type: "chat", Text: "x", Nonce: fmt.Sprint(n)})
	}
	if _, err := r.Apply(g.MemberID, Action{Type: "chat", Text: "x", Nonce: "too-fast"}); err == nil {
		t.Fatal("chat throttle")
	}
}
func TestDisconnectFencesOldGenerationAndWithdrawsMedia(t *testing.T) {
	_, r, h, g := admittedRoom(t)
	apply(t, r, h.MemberID, Action{Type: "grant_control", MemberID: g.MemberID})
	if !r.Disconnect(g.MemberID, 1) || r.driver != h.MemberID {
		t.Fatal("driver not reclaimed")
	}
	generation, err := r.Connect(g.MemberID)
	if err != nil || generation != 2 {
		t.Fatal("reconnect generation", err)
	}
	if r.Connected(g.MemberID, 1) == nil || r.Disconnect(g.MemberID, 1) || !r.members[g.MemberID].view.Connected || r.members[g.MemberID].view.PresenterAllowed {
		t.Fatal("stale connection restored authority")
	}
}
func TestPresenterPermissionAndAnnotationRevokeEpochsIndependent(t *testing.T) {
	_, r, h, g := admittedRoom(t)
	start := Action{Type: "start_present", Title: "IDE", Width: 800, Height: 600}
	if _, err := r.Apply(g.MemberID, start); err == nil {
		t.Fatal("guest presented without permission")
	}
	apply(t, r, h.MemberID, Action{Type: "grant_present", MemberID: g.MemberID, Allowed: true})
	apply(t, r, g.MemberID, start)
	if _, err := r.Apply(g.MemberID, start); err == nil {
		t.Fatal("second source allowed")
	}
	source := r.presentations[0]
	apply(t, r, h.MemberID, Action{Type: "request_annotation", SourceID: source.ID})
	apply(t, r, g.MemberID, Action{Type: "grant_annotation", SourceID: source.ID, MemberID: h.MemberID, Allowed: true})
	var old uint64
	for _, grant := range r.grants {
		if grant.MemberID == h.MemberID {
			old = grant.Epoch
		}
	}
	apply(t, r, h.MemberID, Action{Type: "revoke_annotation", SourceID: source.ID, MemberID: h.MemberID, Blocked: true})
	if _, err := r.Apply(g.MemberID, Action{Type: "grant_annotation", SourceID: source.ID, MemberID: h.MemberID, Allowed: true}); err == nil {
		t.Fatal("presenter lifted host block")
	}
	apply(t, r, h.MemberID, Action{Type: "revoke_annotation", SourceID: source.ID, MemberID: h.MemberID, Blocked: false})
	apply(t, r, g.MemberID, Action{Type: "grant_annotation", SourceID: source.ID, MemberID: h.MemberID, Allowed: true})
	if _, err := r.Apply(h.MemberID, Action{Type: "annotation", SourceID: source.ID, SourceGeneration: 1, GrantEpoch: old, Tool: Pen, Points: []Point{{.5, .5}}}); err == nil {
		t.Fatal("old grant restored")
	}
	if r.driver != h.MemberID {
		t.Fatal("annotation altered terminal driver")
	}
}
func TestExpiryAndHostDisconnectCannotRestoreMedia(t *testing.T) {
	reg, r, h, g := admittedRoom(t)
	apply(t, r, h.MemberID, Action{Type: "grant_present", MemberID: g.MemberID, Allowed: true})
	apply(t, r, g.MemberID, Action{Type: "start_present", Title: "Guest IDE", Width: 800, Height: 600})
	r.Disconnect(h.MemberID, 1)
	if len(r.presentations) != 0 || len(r.grants) != 0 || r.members[g.MemberID].view.PresenterAllowed {
		t.Fatal("host disconnect retained media")
	}
	at := time.Now().Add(-31 * time.Second)
	r.members[g.MemberID].disconnected = &at
	if _, err := reg.Authenticate(h.RoomID, g.Token); err == nil {
		t.Fatal("expired guest restored authority")
	}
}
func TestChatRetentionNonceWindowAndAnnotationClearBounded(t *testing.T) {
	_, r, h, g := admittedRoom(t)
	for n := 0; n < 205; n++ {
		m := r.members[g.MemberID]
		m.chatRate = capability.NewBucket(r.now(), 10)
		m.actionRate = capability.NewBucket(r.now(), 80)
		apply(t, r, g.MemberID, Action{Type: "chat", Text: "message", Nonce: fmt.Sprint(n)})
	}
	if len(r.messages) != 200 || r.messages[0].Seq != 6 {
		t.Fatal("chat retention")
	}
	apply(t, r, h.MemberID, Action{Type: "start_present", Title: "Host IDE", Width: 800, Height: 600})
	source := r.presentations[0]
	mark := Action{Type: "annotation", SourceID: source.ID, SourceGeneration: 1, GrantEpoch: 1, Tool: Pen, Points: []Point{{.5, .5}}}
	apply(t, r, h.MemberID, mark)
	apply(t, r, h.MemberID, Action{Type: "clear_annotations", SourceID: source.ID})
	if len(r.marks) != 0 {
		t.Fatal("clear retained marks")
	}
	if _, err := r.Apply(h.MemberID, mark); err == nil {
		t.Fatal("old clear epoch restored")
	}
	mark.ClearEpoch = 1
	mark.Points = []Point{{1.1, .5}}
	if _, err := r.Apply(h.MemberID, mark); err == nil {
		t.Fatal("unnormalized points accepted")
	}
}
func TestGeometryUpdatesFenceAnnotationsWithoutLiftingHostBlocks(t *testing.T) {
	_, r, h, g := admittedRoom(t)
	apply(t, r, h.MemberID, Action{Type: "start_present", Title: "Host IDE", Width: 800, Height: 600})
	id := r.presentations[0].ID
	apply(t, r, h.MemberID, Action{Type: "revoke_annotation", SourceID: id, MemberID: g.MemberID, Blocked: true})
	if _, err := r.Apply(g.MemberID, Action{Type: "update_present", SourceID: id, Width: 900, Height: 600}); err == nil {
		t.Fatal("guest updated source")
	}
	apply(t, r, h.MemberID, Action{Type: "update_present", SourceID: id, Width: 900, Height: 600})
	if r.presentations[0].Generation != 2 || r.presentations[0].ClearEpoch != 1 {
		t.Fatal("geometry did not fence source")
	}
	found := false
	for _, grant := range r.grants {
		if grant.MemberID == g.MemberID {
			found = true
			if !grant.Blocked || grant.Allowed {
				t.Fatal("geometry lifted host block")
			}
		}
	}
	if !found {
		t.Fatal("host block vanished")
	}
}
func TestAudioJoinWithoutHostMemberRefused(t *testing.T) {
	_, r, h, g := admittedRoom(t)
	delete(r.members, h.MemberID)
	if _, err := r.Apply(g.MemberID, Action{Type: "audio", Joined: true}); err == nil {
		t.Fatal("guest joined without host")
	}
	if r.members[g.MemberID].view.AudioJoined {
		t.Fatal("refused audio changed state")
	}
}
