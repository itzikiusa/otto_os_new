package session

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func createHost(t *testing.T, r *Registry, session string) Credential {
	t.Helper()
	c, err := r.Create(session, "owner", "Host", "Secret session", "claude")
	if err != nil {
		t.Fatal(err)
	}
	return c
}
func joinGuest(t *testing.T, r *Registry, h Credential, role Role) Credential {
	t.Helper()
	invite, err := r.Invite(h.RoomID, "owner", role)
	if err != nil {
		t.Fatal(err)
	}
	g, err := r.Join(h.RoomID, invite, "Guest")
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestInvitationSingleUseAndPendingProjectionPrivate(t *testing.T) {
	r := NewRegistry()
	h := createHost(t, r, "secret-session")
	invite, err := r.Invite(h.RoomID, "owner", Editor)
	if err != nil {
		t.Fatal(err)
	}
	g, err := r.Join(h.RoomID, invite, "Guest")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Join(h.RoomID, invite, "Replay"); err == nil {
		t.Fatal("invitation reused")
	}
	member, err := r.Authenticate(h.RoomID, g.Token)
	if err != nil || member != g.MemberID {
		t.Fatal("pending auth", err)
	}
	if _, err := r.Authenticate("another-room", g.Token); err == nil {
		t.Fatal("cross-room capability")
	}
	s, err := r.Snapshot(h.RoomID, g.MemberID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	if len(fields) != 3 || string(fields["admission"]) != `"pending"` || fields["session_id"] != nil {
		t.Fatal("pending projection disclosed private session")
	}
}

func TestConcurrentAdmissionsNeverExceedFour(t *testing.T) {
	r := NewRegistry()
	h := createHost(t, r, "s")
	guests := []Credential{}
	for range 8 {
		guests = append(guests, joinGuest(t, r, h, Viewer))
	}
	var ok atomic.Int32
	var group sync.WaitGroup
	for _, g := range guests {
		group.Add(1)
		go func(g Credential) {
			defer group.Done()
			if r.Admit(h.RoomID, h.MemberID, g.MemberID, Viewer) == nil {
				ok.Add(1)
			}
		}(g)
	}
	group.Wait()
	if ok.Load() != 3 {
		t.Fatal("concurrent admission capacity", ok.Load())
	}
	s, err := r.Snapshot(h.RoomID, h.MemberID)
	if err != nil {
		t.Fatal(err)
	}
	admitted := 0
	for _, m := range *s.Members {
		if m.Admission == Admitted {
			admitted++
		}
	}
	if admitted != 4 {
		t.Fatal("admitted projection capacity")
	}
}

func TestGuestCannotAdmitOrUpgradeInvitation(t *testing.T) {
	r := NewRegistry()
	h := createHost(t, r, "s")
	g := joinGuest(t, r, h, Viewer)
	if r.Admit(h.RoomID, g.MemberID, g.MemberID, Editor) == nil {
		t.Fatal("guest admitted self")
	}
	if r.Admit(h.RoomID, h.MemberID, g.MemberID, Editor) == nil {
		t.Fatal("viewer invitation upgraded")
	}
	if _, err := r.Invite(h.RoomID, g.MemberID, Viewer); err == nil {
		t.Fatal("member ID used as owner")
	}
}

func TestRoomLimitsAndSessionUniqueness(t *testing.T) {
	r := NewRegistry()
	h := createHost(t, r, "s")
	if _, err := r.Create("s", "owner", "Host", "Title", "claude"); err == nil {
		t.Fatal("duplicate session room")
	}
	for range 8 {
		if _, err := r.Invite(h.RoomID, "owner", Viewer); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Invite(h.RoomID, "owner", Viewer); err == nil {
		t.Fatal("invite capacity")
	}
	for n := 1; n < 32; n++ {
		createHost(t, r, fmt.Sprint(n))
	}
	if _, err := r.Create("overflow", "another-owner", "Host", "Title", "claude"); err == nil {
		t.Fatal("global room capacity")
	}
}

func TestRegistryExactTTLAndNameByteBounds(t *testing.T) {
	now := time.Now()
	r := NewRegistry(Options{Now: func() time.Time { return now }})
	h := createHost(t, r, "s")
	invite, err := r.Invite(h.RoomID, "owner", Editor)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(InviteTTL)
	if _, err := r.Join(h.RoomID, invite, "Guest"); err == nil {
		t.Fatal("invite accepted at TTL equality")
	}
	if _, err := r.Create("long-name", "owner", strings.Repeat("🔥", 30), "Title", "claude"); err != nil {
		t.Fatal("120 UTF8 bytes rejected")
	}
	if _, err := r.Create("too-long", "owner", strings.Repeat("🔥", 31), "Title", "claude"); err == nil {
		t.Fatal("byte limit treated as rune limit")
	}
	for _, name := range []string{" ", "control\x00"} {
		if _, err := r.Create("bad", "owner", name, "Title", "claude"); err == nil {
			t.Fatal("invalid name accepted")
		}
	}
	now = now.Add(RoomTTL - InviteTTL)
	if _, err := r.Authenticate(h.RoomID, h.Token); err == nil {
		t.Fatal("room accepted at TTL equality")
	}
}

func TestPendingAndDisconnectedValidityUseDifferentClocks(t *testing.T) {
	now := time.Now()
	r := NewRegistry(Options{Now: func() time.Time { return now }})
	h := createHost(t, r, "s")
	room, err := r.Get(h.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := room.Connect(h.MemberID); err != nil {
		t.Fatal(err)
	}
	g := joinGuest(t, r, h, Editor)
	now = now.Add(PendingTTL - time.Nanosecond)
	if _, err := r.Authenticate(h.RoomID, g.Token); err != nil {
		t.Fatal("pending expired early", err)
	}
	now = now.Add(time.Nanosecond)
	if _, err := r.Authenticate(h.RoomID, g.Token); err == nil {
		t.Fatal("pending accepted at TTL equality")
	}
	g = joinGuest(t, r, h, Editor)
	if err := r.Admit(h.RoomID, h.MemberID, g.MemberID, Editor); err != nil {
		t.Fatal(err)
	}
	now = now.Add(Grace)
	if _, err := r.Authenticate(h.RoomID, g.Token); err == nil {
		t.Fatal("disconnected admitted credential accepted at grace equality")
	}
}
