package session

import (
	"context"
	"testing"
)

func TestTerminalPreflightPreservesAdmissionDuplicateConnectionAndCapturedProcessOrder(t *testing.T) {
	f := actualServiceFixture(t)
	host, e := f.service.registry.Create("session", f.owner, "Host", "Session", "shell")
	if e != nil {
		t.Fatal(e)
	}
	room, _ := f.service.registry.Get(host.RoomID)
	if _, e = f.service.PrepareTerminal(context.Background(), host.RoomID, host.MemberID); e == nil || e.Error() != "forbidden: Connect the room before viewing the terminal" {
		t.Fatal(e)
	}
	room.mu.Lock()
	room.members[host.MemberID].terminalActive = true
	room.mu.Unlock()
	if _, e = f.service.PrepareTerminal(context.Background(), host.RoomID, host.MemberID); e == nil || e.Error() != "conflict: This member already has a terminal connection" {
		t.Fatal(e)
	}
	room.mu.Lock()
	room.members[host.MemberID].terminalActive = false
	room.mu.Unlock()
	if _, e = room.Connect(host.MemberID); e != nil {
		t.Fatal(e)
	}
	if _, e = f.service.PrepareTerminal(context.Background(), host.RoomID, host.MemberID); e == nil || e.Error() != "unauthorized" {
		t.Fatal("missing actual captured live process accepted", e)
	}
}
