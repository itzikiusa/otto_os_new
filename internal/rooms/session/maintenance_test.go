package session

import (
	"testing"
	"time"
)

func TestSweepHeartbeatReclaimsAndRetiresDisconnectedMembers(t *testing.T) {
	_, r, h, g := admittedRoom(t)
	now := r.now()
	r.now = func() time.Time { return now }
	apply(t, r, h.MemberID, Action{Type: "grant_control", MemberID: g.MemberID})
	r.members[g.MemberID].heartbeat = now.Add(-10 * time.Second)
	changed, reclaim := r.Sweep(now)
	if !changed || !reclaim || r.members[g.MemberID].view.Connected || r.driver != h.MemberID {
		t.Fatal("heartbeat sweep did not disconnect/reclaim")
	}
	now = now.Add(Grace)
	changed, _ = r.Sweep(now)
	if !changed || r.members[g.MemberID] != nil {
		t.Fatal("guest grace did not retire member")
	}
}
func TestAudioSettlingRequiresHostACKAndClearsWithoutGrantingEnforcement(t *testing.T) {
	_, r, h, g := admittedRoom(t)
	now := r.now()
	r.now = func() time.Time { return now }
	apply(t, r, h.MemberID, Action{Type: "audio", Joined: true})
	apply(t, r, g.MemberID, Action{Type: "audio", Joined: true})
	old := r.audioEpoch
	sub := r.Subscribe()
	defer sub.Close()
	now = now.Add(3 * time.Second)
	if !r.SettleAudio() {
		t.Fatal("audio deadline did not settle")
	}
	if r.members[h.MemberID].view.AudioJoined || r.members[g.MemberID].view.AudioJoined || r.audioEpoch != old+1 || r.audioEnforcedEpoch == r.audioEpoch {
		t.Fatal("unacknowledged media retained or falsely enforced")
	}
	n, err := sub.TryRecv()
	if err != nil || n.Event.Type != "error" || n.Event.Code != "audio_unavailable" {
		t.Fatal("missing source audio failure", err)
	}
}
func TestRoomEndRetainsEndedNoticeAndReleasesCapacityForSameSession(t *testing.T) {
	r := NewRegistry()
	h := createHost(t, r, "s")
	room, err := r.Get(h.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	sub := room.Subscribe()
	defer sub.Close()
	room.End("The host ended the room")
	if _, err := r.Authenticate(h.RoomID, h.Token); err == nil {
		t.Fatal("ended capability remained valid")
	}
	n, err := sub.TryRecv()
	if err != nil || n.Event.Type != "ended" || n.Event.Reason != "The host ended the room" {
		t.Fatal("ended notice lost", err)
	}
	if _, err := r.Create("s", "owner", "Host", "Title", "claude"); err != nil {
		t.Fatal("ended room retained session capacity", err)
	}
}

func TestSourceMaintenanceSweepExactHeartbeatAndAudioSequence(t *testing.T) {
	now := time.Now()
	reg := NewRegistry(Options{Now: func() time.Time { return now }})
	host := createHost(t, reg, "source-maintenance")
	r, _ := reg.Get(host.RoomID)
	if _, e := r.Connect(host.MemberID); e != nil {
		t.Fatal(e)
	}
	if changed, reclaim := r.Sweep(now); changed || reclaim {
		t.Fatal("fresh heartbeat changed state")
	}
	r.mu.Lock()
	r.members[host.MemberID].heartbeat = now.Add(-11 * time.Second)
	r.mu.Unlock()
	if changed, reclaim := r.Sweep(now); !changed || !reclaim {
		t.Fatal("silent host did not disconnect/reclaim")
	}
	r.mu.Lock()
	if r.members[host.MemberID].view.Connected {
		t.Fatal("host remained connected")
	}
	r.members[host.MemberID].view.AudioJoined = true
	pending := now.Add(-4 * time.Second)
	r.audioPendingSince = &pending
	epoch := r.audioEpoch
	r.mu.Unlock()
	if !r.SettleAudio() {
		t.Fatal("unconfirmed audio not settled")
	}
	r.mu.Lock()
	if r.audioEpoch != epoch+1 || r.members[host.MemberID].view.AudioJoined {
		t.Fatal("settlement did not bump epoch/mute")
	}
	r.audioPendingSince = &pending
	r.mu.Unlock()
	if r.SettleAudio() {
		t.Fatal("empty audio change reported as visible change")
	}
	r.mu.Lock()
	if r.audioEnforcedEpoch != r.audioEpoch {
		t.Fatal("empty epoch not enforced")
	}
	r.audioPendingSince = &now
	r.mu.Unlock()
	if r.SettleAudio() {
		t.Fatal("not-due audio settled")
	}
}
