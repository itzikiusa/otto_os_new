package sessionmanager

import (
	"errors"
	"math"
	"testing"

	"otto/internal/core"
)

func requireAuthorityError(t *testing.T, err error, kind core.Kind, detail string) {
	t.Helper()
	var typed core.Error
	if !errors.As(err, &typed) || typed.Kind != kind || typed.Detail != detail {
		t.Fatalf("error=%v want %v %q", err, kind, detail)
	}
}

// These are direct source room_authority.rs transition contracts, independent
// of transport authentication. Queued writes retain the very same epoch cell.
func TestRoomAuthorityRevokeFencesPendingWriterAndPassiveTrafficCannotTakeOver(t *testing.T) {
	var a authorityState
	if err := a.begin("room", "owner", "host", 7); err != nil {
		t.Fatal(err)
	}
	guest := "guest"
	epoch, err := a.grant("room", &guest)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.checkRoom("room", "guest", epoch, 7); err != nil {
		t.Fatal(err)
	}
	captured := a.authorization()
	requireAuthorityError(t, a.human("owner", false, true, 7), core.Forbidden, "another room participant controls input")
	requireAuthorityError(t, a.human("owner", true, false, 7), core.Forbidden, "session input is controlled by its room host")
	requireAuthorityError(t, a.human("admin", false, false, 7), core.Forbidden, "session input is controlled by its room host")
	if err = a.human("owner", false, false, 7); err != nil {
		t.Fatal(err)
	}
	if captured.Epoch.Load() == captured.Expected {
		t.Fatal("host takeover did not fence an already queued write")
	}
	requireAuthorityError(t, a.checkRoom("room", "guest", epoch, 7), core.Forbidden, "terminal control changed; request control again")
	snap := a.snapshot()
	if snap == nil || snap.Driver != nil || snap.Epoch <= epoch {
		t.Fatalf("host takeover=%+v", snap)
	}
}

func TestRoomAuthorityGenerationChangeRejectsGuestAndAutomationEndsOldRoom(t *testing.T) {
	var a authorityState
	if err := a.begin("room", "owner", "host", 7); err != nil {
		t.Fatal(err)
	}
	captured := a.authorization()
	requireAuthorityError(t, a.checkRoom("room", "host", captured.Expected, 8), core.Conflict, "shared process has changed")
	if err := a.automation(8); err != nil {
		t.Fatal(err)
	}
	if a.snapshot() != nil || captured.Epoch.Load() == captured.Expected {
		t.Fatal("new process carried old room/queued authorization")
	}
	requireAuthorityError(t, a.checkRoom("room", "host", captured.Expected, 8), core.Forbidden, "room authority has ended")
}

func TestRoomAuthorityReconnectFencesCurrentGrantAndWrongEndDoesNothing(t *testing.T) {
	var a authorityState
	if err := a.begin("room", "owner", "host", 7); err != nil {
		t.Fatal(err)
	}
	guest := "guest"
	first, err := a.grant("room", &guest)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.connect("room", "spectator")
	if err != nil {
		t.Fatal(err)
	}
	if second <= first {
		t.Fatal("reconnect failed to fence old frames")
	}
	if err = a.checkRoom("room", "guest", second, 7); err != nil {
		t.Fatal(err)
	}
	a.end("different-room")
	if a.snapshot() == nil {
		t.Fatal("wrong room ended authority")
	}
	third, err := a.connect("room", "guest")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.checkRoom("room", "host", third, 7); err != nil {
		t.Fatal(err)
	}
	a.end("room")
	if a.snapshot() != nil {
		t.Fatal("ended room retained lease")
	}
}

func TestRoomAuthorityEpochExhaustionNeverIssuesReusedGrant(t *testing.T) {
	var a authorityState
	if err := a.begin("room", "owner", "host", 7); err != nil {
		t.Fatal(err)
	}
	a.epoch = math.MaxUint64
	a.writerEpoch.Store(math.MaxUint64)
	guest := "guest"
	_, err := a.grant("room", &guest)
	requireAuthorityError(t, err, core.Conflict, "terminal control epoch exhausted")
	snap := a.snapshot()
	if snap == nil || snap.Driver != nil || snap.Epoch != math.MaxUint64 {
		t.Fatalf("overflow changed lease=%+v", snap)
	}
}
