package session

import (
	"github.com/google/uuid"
	"otto/internal/rooms/session/recap"
	"path/filepath"
	"testing"
	"time"
)

func captureFixture(t *testing.T) (*Room, *captureState, *recap.Archive, Credential) {
	t.Helper()
	reg := NewRegistry()
	host, e := reg.Create("session", "owner", "Host", "Session", "shell")
	if e != nil {
		t.Fatal(e)
	}
	room, _ := reg.Get(host.RoomID)
	if _, e = room.Connect(host.MemberID); e != nil {
		t.Fatal(e)
	}
	store, e := recap.OpenStore(filepath.Join(t.TempDir(), "archives"))
	if e != nil {
		t.Fatal(e)
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	a, e := store.Create(recap.Metadata{ID: uuid.NewString(), OwnerID: "owner", RoomID: host.RoomID, SessionID: "session", SessionTitle: "Session", CreatedAt: stamp, UpdatedAt: stamp, Status: recap.AwaitingConsent, CaptureEpoch: 1, QuotaBytes: recap.Quota, SummaryStatus: recap.SummaryIdle})
	if e != nil {
		t.Fatal(e)
	}
	room.mu.Lock()
	c := newCaptureQueue(room, a)
	room.capture = c
	room.mu.Unlock()
	t.Cleanup(func() {
		c.close()
		select {
		case <-c.done:
		case <-time.After(3 * time.Second):
			t.Error("archive writer not joined")
		}
	})
	return room, c, a, host
}
func TestCaptureQueueFinalizationWaitsForActualArchiveWrites(t *testing.T) {
	room, c, a, host := captureFixture(t)
	room.mu.Lock()
	if e := c.consent.Consent(host.MemberID, 1, true); e != nil {
		t.Fatal(e)
	}
	if e := c.consent.Start(1); e != nil {
		t.Fatal(e)
	}
	c.publish(nil)
	room.mu.Unlock()
	locked := make(chan struct{})
	release := make(chan struct{})
	written := make(chan struct{})
	go func() {
		defer close(written)
		_, _ = a.AppendIf(1, recap.Terminal("eA=="), func() bool { close(locked); <-release; return true })
	}()
	<-locked
	room.mu.Lock()
	room.recordProcessed(1, recap.Terminal("ZmluYWw="))
	c.consent.Finalize()
	c.publish(nil)
	room.mu.Unlock()
	go room.finalizeCapture(c.view.ID, 1)
	time.Sleep(150 * time.Millisecond)
	room.mu.Lock()
	if c.view.State != recap.Finalizing || c.view.PendingJobs != 0 || c.queued.Load() == 0 {
		t.Error("finalized before actual archive write")
	}
	room.mu.Unlock()
	close(release)
	<-written
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		room.mu.Lock()
		stopped := c.view.State == recap.Stopped
		room.mu.Unlock()
		if stopped {
			d, e := a.Detail(0, 100)
			if e != nil {
				t.Fatal(e)
			}
			found := false
			for _, e := range d.Events {
				raw, _ := e.Payload.MarshalJSON()
				if string(raw) == `{"type":"terminal","data_base64":"ZmluYWw="}` {
					found = true
				}
			}
			if !found {
				t.Fatal("final queued event absent")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("finalization did not finish")
}
func TestCapturePresentationSourceTokensAndSequencesInvalidated(t *testing.T) {
	room, c, _, host := captureFixture(t)
	room.mu.Lock()
	defer room.mu.Unlock()
	for n := 0; n < 100; n++ {
		p := Presentation{ID: uuid.NewString(), MemberID: host.MemberID, Generation: 1, Title: "Screen", Width: 100, Height: 100}
		e, _ := recap.Payload("presentation", map[string]any{"operation": "start", "presentation": p})
		room.record(e)
		token := c.sources[p.ID]
		if token == nil || token.Load() != 1 {
			t.Fatal("source not tracked")
		}
		_ = c.sequences.Accept("screen:"+p.ID+":1", 1, 0, true)
		e, _ = recap.Payload("presentation", map[string]any{"operation": "stop", "presentation": p})
		room.record(e)
		if token.Load() != 0 || len(c.sources) != 0 || len(c.sequences) != 0 {
			t.Fatal("departed source still eligible")
		}
	}
}

func TestCaptureDomainHooksRecordChatAndInterruptNewAdmissions(t *testing.T) {
	room, c, a, host := captureFixture(t)
	room.mu.Lock()
	_ = c.consent.Consent(host.MemberID, 1, true)
	_ = c.consent.Start(1)
	started := room.now()
	c.started = &started
	c.publish(nil)
	room.mu.Unlock()
	snapshot, e := room.Snapshot(host.MemberID)
	if e != nil || snapshot.Recap == nil || snapshot.Recap.State != recap.Capturing {
		t.Fatal("active capture absent from source projection", e)
	}
	if _, e = room.Apply(host.MemberID, Action{Type: "chat", Text: "saved source chat", Nonce: "once"}); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(time.Second)
	found := false
	for time.Now().Before(deadline) {
		d, e := a.Detail(0, 100)
		if e != nil {
			t.Fatal(e)
		}
		for _, event := range d.Events {
			if event.Payload.Kind() == "chat" {
				found = true
			}
		}
		if found {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !found {
		t.Fatal("source chat was not recorded")
	}
	room.mu.Lock()
	id := "pending-guest"
	now := room.now()
	room.members[id] = newMember(now, "Guest", Viewer, room.members[host.MemberID].hash, Pending)
	room.members[id].view.ID = id
	if e = room.admit(host.MemberID, id, Viewer); e != nil {
		t.Fatal(e)
	}
	if c.view.Epoch != 2 || c.view.State != recap.Paused {
		t.Error("new admission did not revoke capture")
	}
	room.mu.Unlock()
}
func TestCaptureConsentAndPauseActionsUseActualInstalledCapture(t *testing.T) {
	room, c, _, host := captureFixture(t)
	if _, e := room.Apply(host.MemberID, Action{Type: "recap_consent", Epoch: 1, Allow: true}); e != nil {
		t.Fatal("installed archive consent refused", e)
	}
	s, e := room.Snapshot(host.MemberID)
	if e != nil || s.Recap == nil || s.Recap.State != recap.Ready {
		t.Fatal("unanimous consent did not stay ready", e)
	}
	if _, e = room.Apply(host.MemberID, Action{Type: "recap_pause"}); e != nil {
		t.Fatal(e)
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	if c.view.State != recap.Paused || c.view.Epoch != 2 || len(c.view.ConsentedMemberIDs) != 0 {
		t.Fatal("pause did not revoke prior generation")
	}
}
