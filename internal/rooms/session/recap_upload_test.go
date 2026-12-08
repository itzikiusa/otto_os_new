package session

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"otto/internal/rooms/session/recap"
	"testing"
	"time"
)

func uploadFixture(t *testing.T) (serviceFixture, *Room, *captureState, *recap.Archive, Credential) {
	t.Helper()
	f := actualServiceFixture(t)
	room, c, a, host := captureFixture(t)
	room.owner = f.owner
	// The actual owner-scoped archive fixture is created by the existing Store;
	// expose that exact private Store to this service, not a fake repository.
	disk, e := f.service.archiveStore()
	if e != nil {
		t.Fatal(e)
	}
	metadata := a.Metadata()
	metadata.OwnerID = f.owner
	a, e = disk.Create(metadata)
	if e != nil {
		t.Fatal(e)
	}
	c.close()
	<-c.done
	room.mu.Lock()
	c = newCaptureQueue(room, a)
	room.capture = c
	_ = c.consent.Consent(host.MemberID, 1, true)
	_ = c.consent.Start(1)
	now := room.now()
	c.started = &now
	c.publish(nil)
	m := room.members[host.MemberID]
	m.view.AudioJoined = true
	m.view.Muted = false
	c.audioWindows[host.MemberID] = []recap.AudioWindow{{Start: 0}}
	room.mu.Unlock()
	f.service.registry.mu.Lock()
	f.service.registry.rooms[room.id] = room
	f.service.registry.mu.Unlock()
	f.service.mu.Lock()
	f.service.captures[c] = struct{}{}
	f.service.mu.Unlock()
	return f, room, c, a, host
}
func pcmFixture() []byte {
	b := make([]byte, 32044)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 16000)
	binary.LittleEndian.PutUint32(b[28:], 32000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], 32000)
	return b
}
func TestAudioUploadUsesRealConsentQueueAndPersistsRealValidationFailure(t *testing.T) {
	f, room, c, a, host := uploadFixture(t)
	room.mu.Lock()
	generation := room.members[host.MemberID].view.Generation
	room.mu.Unlock()
	request := RecapAudioRequest{CaptureEpoch: 1, MemberID: host.MemberID, MemberGeneration: generation, Sequence: 1, OffsetMS: 0, DurationMS: 1000, WAVBase64: base64.StdEncoding.EncodeToString(pcmFixture())}
	if e := f.service.RecapAudio(context.Background(), f.actor, a.Metadata().ID, request); e == nil {
		t.Fatal("foreign owner accepted")
	}
	if e := f.service.RecapAudio(context.Background(), f.owner, a.Metadata().ID, request); e != nil {
		t.Fatal(e)
	}
	if e := f.service.RecapAudio(context.Background(), f.owner, a.Metadata().ID, request); e == nil {
		t.Fatal("replay accepted")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		detail, e := a.Detail(0, 100)
		if e != nil {
			t.Fatal(e)
		}
		pending, gap, speech := false, false, false
		for _, event := range detail.Events {
			switch event.Payload.Kind() {
			case "audio_pending":
				pending = true
			case "gap":
				gap = true
			case "speech":
				speech = true
			}
		}
		room.mu.Lock()
		jobs := c.view.PendingJobs
		room.mu.Unlock()
		if pending && gap && jobs == 0 {
			if speech {
				t.Fatal("invalid real configuration produced speech success")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("failed recognition was not saved and joined")
}
func TestScreenAndGapUploadsRefuseStaleSourcesAndExpiredConsentBeforeChild(t *testing.T) {
	f, room, c, a, _ := uploadFixture(t)
	image := []byte{0xff, 0xd8, 0xff, 0xc0, 0, 8, 8, 2, 208, 5, 0, 0}
	if e := f.service.RecapScreen(context.Background(), f.owner, a.Metadata().ID, RecapScreenRequest{CaptureEpoch: 1, SourceID: "absent", SourceGeneration: 1, Sequence: 1, JPEGBase64: base64.StdEncoding.EncodeToString(image)}); e == nil {
		t.Fatal("absent source accepted")
	}
	if e := f.service.RecapGap(context.Background(), f.owner, a.Metadata().ID, RecapGapRequest{CaptureEpoch: 1, Kind: "audio", Reason: "explicit private fixture gap"}); e != nil {
		t.Fatal(e)
	}
	room.mu.Lock()
	c.consent.Interrupt(room.recapRequired(), false)
	c.publish(nil)
	room.mu.Unlock()
	if e := f.service.RecapGap(context.Background(), f.owner, a.Metadata().ID, RecapGapRequest{CaptureEpoch: 1, Kind: "audio", Reason: "stale"}); e == nil {
		t.Fatal("stale consent accepted")
	}
}
