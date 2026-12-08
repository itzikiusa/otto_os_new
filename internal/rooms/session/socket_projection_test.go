package session

import (
	"context"
	"testing"
)

func TestSourceSocketProjectionChecksCurrentGenerationBeforeLagAndTarget(t *testing.T) {
	f := actualServiceFixture(t)
	h, e := f.service.registry.Create("session", f.owner, "Host", "Session", "shell")
	if e != nil {
		t.Fatal(e)
	}
	r, _ := f.service.registry.Get(h.RoomID)
	generation, e := r.Connect(h.MemberID)
	if e != nil {
		t.Fatal(e)
	}
	other := "another-member"
	event, keep := f.service.ProjectNotice(context.Background(), h.RoomID, h.MemberID, generation, &Notice{To: &other, Event: Event{Type: "error", Code: "private", Message: "targeted"}})
	if event != nil || !keep {
		t.Fatal("foreign targeted event disclosed or closed sender")
	}
	event, keep = f.service.ProjectNotice(context.Background(), h.RoomID, h.MemberID, generation, &Notice{Event: Event{Type: "annotation", Annotation: &Annotation{ID: "removed-mark"}}})
	if event != nil || !keep {
		t.Fatal("revoked queued annotation disclosed")
	}
	if _, e = r.Connect(h.MemberID); e != nil {
		t.Fatal(e)
	}
	event, keep = f.service.ProjectNotice(context.Background(), h.RoomID, h.MemberID, generation, nil)
	if event == nil || event.Type != "ended" || event.Reason != "Membership ended or reconnected elsewhere" || keep {
		t.Fatal("stale generation masked by lag")
	}
	r.End("explicit")
	event, keep = f.service.ProjectNotice(context.Background(), h.RoomID, h.MemberID, generation, nil)
	if event == nil || event.Reason != "Room ended" || keep {
		t.Fatal("ended room ordering wrong")
	}
}
