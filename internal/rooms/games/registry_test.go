package games

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func failed(t *testing.T, e error) {
	t.Helper()
	if e == nil {
		t.Fatal("expected rejection")
	}
}
func value(t *testing.T, s string) Value {
	t.Helper()
	v, e := ParseValue([]byte(s))
	must(t, e)
	return v
}
func fixture(t *testing.T, kind GameKind, guests int) (*Registry, Credential, []Credential, *Room) {
	t.Helper()
	r := NewRegistry()
	h, e := r.Create("owner", "Host", Config{Game: kind, Map: kind.Maps()[0]})
	must(t, e)
	gs := []Credential{}
	for i := 0; i < guests; i++ {
		g, e := r.Join(h.RoomID, *h.Invite, "Guest")
		must(t, e)
		gs = append(gs, g)
	}
	room, e := r.Get(h.RoomID)
	must(t, e)
	return r, h, gs, room
}
func start(t *testing.T, r *Room) []uint64 {
	t.Helper()
	ids := []uint64{}
	for i := range r.View().Members {
		id, e := r.Connect(i)
		must(t, e)
		ids = append(ids, id)
		must(t, r.Apply(i, id, Command{Type: Ready, Ready: true}))
	}
	v := r.View()
	must(t, r.Apply(0, ids[0], Command{Type: Start, Round: v.Round, Generation: v.Generation}))
	return ids
}
func packet(t *testing.T, r *Room, kind CommandKind, seq uint64, raw string) Command {
	v := r.View()
	return Command{Type: kind, Round: v.Round, Generation: v.Generation, Seq: seq, Data: value(t, raw)}
}
func finish(t *testing.T, r *Room) Command {
	v := r.View()
	return Command{Type: Finish, Round: v.Round, Generation: v.Generation, Result: value(t, `{"winner":0}`)}
}
func TestCatalogListsEveryGameKind(t *testing.T) {
	if len(catalog) != 2 {
		t.Fatal("catalog has a kind the enum lacks")
	}
	if !slices.Contains(Kart.Maps(), "meadow") || !slices.Contains(Shooter.Maps(), "deadcity") {
		t.Fatal("source map inventory")
	}
	for _, k := range []GameKind{Shooter, Kart} {
		want := map[GameKind]string{Shooter: `"shooter"`, Kart: `"kart"`}[k]
		wire, e := json.Marshal(k)
		must(t, e)
		if string(wire) != want {
			t.Fatalf("game kind wire %s != %s", wire, want)
		}
		if len(k.Maps()) == 0 || k.Capacity() < 2 {
			t.Fatal(k)
		}
	}
	if Shooter.Capacity() != 4 || Kart.Capacity() != 8 {
		t.Fatal("capacity")
	}
	m := Shooter.Maps()
	m[0] = "changed"
	if Shooter.Maps()[0] != "isle" {
		t.Fatal("catalog mutable")
	}
}
func TestInviteAdmitsGuestsUpToEachGameCapacity(t *testing.T) {
	for _, k := range []GameKind{Shooter, Kart} {
		r, h, gs, room := fixture(t, k, k.Capacity()-1)
		_, e := r.Join(h.RoomID, *h.Invite, "Extra")
		failed(t, e)
		for i, m := range room.View().Members {
			if m.Slot != i {
				t.Fatal("slot")
			}
		}
		slot, e := r.Authenticate(h.RoomID, gs[len(gs)-1].Token)
		must(t, e)
		if slot != k.Capacity()-1 {
			t.Fatal(slot)
		}
		_, e = r.Authenticate(h.RoomID, *h.Invite)
		failed(t, e)
		other, e := r.Create("other", "Other", Config{k, k.Maps()[0]})
		must(t, e)
		_, e = r.Authenticate(other.RoomID, gs[0].Token)
		failed(t, e)
		_, e = r.Join(h.RoomID, strings.Repeat("x", 43), "Bad")
		failed(t, e)
	}
}
func TestJoinsCloseOnceMatchStartsAndEntriesAreBounded(t *testing.T) {
	r, h, _, room := fixture(t, Kart, 1)
	start(t, room)
	_, e := r.Join(h.RoomID, *h.Invite, "Late")
	failed(t, e)
	r, h, _, room = fixture(t, Shooter, 0)
	for i := 1; i < MaxMemberEntries; i++ {
		_, e = r.Join(h.RoomID, *h.Invite, "Guest")
		must(t, e)
		id, e := room.Connect(i)
		must(t, e)
		must(t, room.Apply(i, id, Command{Type: Leave}))
	}
	_, e = r.Join(h.RoomID, *h.Invite, "Overflow")
	failed(t, e)
}
func TestGuestLeaveKeepsRoomAndHostLeaveClosesIt(t *testing.T) {
	r, h, gs, room := fixture(t, Kart, 2)
	ids := start(t, room)
	must(t, room.Apply(1, ids[1], Command{Type: Leave}))
	v := room.View()
	if !v.Members[1].Left || v.Phase != Playing || v.Paused {
		t.Fatal(v)
	}
	_, e := room.Connect(1)
	failed(t, e)
	_, e = r.Authenticate(h.RoomID, gs[0].Token)
	failed(t, e)
	must(t, room.Apply(0, ids[0], packet(t, room, Snapshot, 1, `{"tick":1}`)))
	must(t, room.Apply(0, ids[0], Command{Type: Leave}))
	if room.View().Phase != Closed {
		t.Fatal("not closed")
	}
}
func TestGraceExpiryDropsGuestsButClosesForHost(t *testing.T) {
	_, _, _, room := fixture(t, Kart, 2)
	ids := start(t, room)
	room.Disconnect(2, ids[2])
	if !room.View().Paused {
		t.Fatal("not paused")
	}
	room.Maintain(time.Now().Add(21 * time.Second))
	v := room.View()
	if !v.Members[2].Left || v.Paused || v.Phase != Playing {
		t.Fatal(v)
	}
	room.Disconnect(0, ids[0])
	room.Maintain(time.Now().Add(21 * time.Second))
	if room.View().Phase != Closed {
		t.Fatal("host grace")
	}
}
func TestSnapshotsFanOutAndInputsReachHostWithSlot(t *testing.T) {
	_, _, _, room := fixture(t, Kart, 3)
	sub := room.Subscribe()
	defer sub.Close()
	ids := start(t, room)
	must(t, room.Apply(0, ids[0], packet(t, room, Snapshot, 1, `{"tick":1}`)))
	must(t, room.Apply(2, ids[2], packet(t, room, Input, 1, `{"steer":1}`)))
	failed(t, room.Apply(0, ids[0], packet(t, room, Input, 1, `{}`)))
	failed(t, room.Apply(1, ids[1], packet(t, room, Snapshot, 1, `{}`)))
	snap, inputs := 0, 0
	for {
		n, e := sub.TryRecv()
		if errors.Is(e, ErrEmpty) {
			break
		}
		must(t, e)
		switch n.Event.Type {
		case SnapshotEvent:
			snap++
			if n.To.Includes(0) || !n.To.Includes(1) || !n.To.Includes(2) || !n.To.Includes(3) {
				t.Fatal("fanout")
			}
		case InputEvent:
			inputs++
			if n.Event.Slot != 2 || n.To != One(0) {
				t.Fatal("input target")
			}
		}
	}
	if snap != 1 || inputs != 1 {
		t.Fatal(snap, inputs)
	}
}
func TestStartRequiresTwoReadyMembersAndHost(t *testing.T) {
	_, _, _, room := fixture(t, Shooter, 0)
	h, e := room.Connect(0)
	must(t, e)
	must(t, room.Apply(0, h, Command{Type: Ready, Ready: true}))
	v := room.View()
	failed(t, room.Apply(0, h, Command{Type: Start, Round: v.Round, Generation: v.Generation}))
	_, _, _, room = fixture(t, Shooter, 2)
	ids := []uint64{}
	for i := 0; i < 3; i++ {
		id, e := room.Connect(i)
		must(t, e)
		ids = append(ids, id)
	}
	for i := 0; i < 2; i++ {
		must(t, room.Apply(i, ids[i], Command{Type: Ready, Ready: true}))
	}
	v = room.View()
	c := Command{Type: Start, Round: v.Round, Generation: v.Generation}
	failed(t, room.Apply(0, ids[0], c))
	must(t, room.Apply(2, ids[2], Command{Type: Ready, Ready: true}))
	failed(t, room.Apply(1, ids[1], c))
	must(t, room.Apply(0, ids[0], c))
	failed(t, room.Apply(1, ids[1], Command{Type: Input, Round: 0, Generation: v.Generation, Seq: 1, Data: value(t, `{}`)}))
	must(t, room.Apply(1, ids[1], packet(t, room, Input, 1, `{"f":1}`)))
	failed(t, room.Apply(1, ids[1], packet(t, room, Input, 1, `{}`)))
}
func TestHostRematchResetsRoundGuestOnlyFlags(t *testing.T) {
	_, _, _, room := fixture(t, Kart, 1)
	ids := start(t, room)
	failed(t, room.Apply(1, ids[1], Command{Type: Rematch}))
	failed(t, room.Apply(1, ids[1], finish(t, room)))
	must(t, room.Apply(0, ids[0], finish(t, room)))
	must(t, room.Apply(1, ids[1], Command{Type: Rematch}))
	v := room.View()
	if !v.Members[1].Rematch || v.Round != 1 {
		t.Fatal(v)
	}
	must(t, room.Apply(0, ids[0], Command{Type: Rematch}))
	v = room.View()
	if v.Round != 2 || v.Phase != Lobby {
		t.Fatal(v)
	}
	for _, m := range v.Members {
		if m.Ready || m.Rematch {
			t.Fatal(m)
		}
	}
}
func TestReconnectInvalidatesOldSocketCleanup(t *testing.T) {
	_, _, _, room := fixture(t, Shooter, 1)
	first, e := room.Connect(0)
	must(t, e)
	_, e = room.Connect(0)
	failed(t, e)
	room.Disconnect(0, first)
	second, e := room.Connect(0)
	must(t, e)
	room.Disconnect(0, first)
	if !room.View().Members[0].Connected {
		t.Fatal("old cleanup")
	}
	failed(t, room.Apply(0, first, Command{Type: Ready, Ready: true}))
	room.Disconnect(0, second)
	room.Maintain(time.Now().Add(21 * time.Second))
	if room.View().Phase != Closed {
		t.Fatal("grace")
	}
}
func TestMapPayloadAndMessageRateBounded(t *testing.T) {
	r := NewRegistry()
	_, e := r.Create("owner", "Host", Config{Kart, "isle"})
	failed(t, e)
	_, _, _, room := fixture(t, Shooter, 1)
	ids := start(t, room)
	failed(t, room.Apply(0, ids[0], packet(t, room, Snapshot, 1, `{"large":"`+strings.Repeat("a", 16384)+`"}`)))
	failed(t, room.Apply(1, ids[1], packet(t, room, Input, 1, `{"large":"`+strings.Repeat("a", 1024)+`"}`)))
	for i := 0; i < 20; i++ {
		_ = room.Apply(0, ids[0], Command{Type: Ping})
	}
	e = room.Apply(0, ids[0], Command{Type: Ping})
	if e == nil || !strings.Contains(e.Error(), RateLimited) {
		t.Fatal("rate bound")
	}
}
func TestConcurrentRedemptionNeverExceedsCapacity(t *testing.T) {
	r, h, _, room := fixture(t, Shooter, 0)
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := r.Join(h.RoomID, *h.Invite, "Guest"); e == nil {
				admitted.Add(1)
			}
		}()
	}
	wg.Wait()
	if admitted.Load() != 3 || len(room.View().Members) != 4 {
		t.Fatal("capacity race")
	}
}
func TestCapacityAndAbandonedRoomsBounded(t *testing.T) {
	r, h, _, room := fixture(t, Shooter, 0)
	_, e := r.Create("owner", "Host", Config{Shooter, "isle"})
	must(t, e)
	_, e = r.Create("owner", "Host", Config{Shooter, "isle"})
	failed(t, e)
	room.Maintain(time.Now().Add(21 * time.Second))
	_, e = r.Create("owner", "Host", Config{Shooter, "isle"})
	must(t, e)
	_, e = r.Get(h.RoomID)
	failed(t, e)
	for i := 0; i < 30; i++ {
		_, e = r.Create(string(rune('A'+i)), "Host", Config{Shooter, "isle"})
		must(t, e)
	}
	_, e = r.Create("overflow", "Host", Config{Shooter, "isle"})
	failed(t, e)
}
func TestPauseReconnectRejectsOldGenerationPackets(t *testing.T) {
	_, _, _, room := fixture(t, Shooter, 1)
	sub := room.Subscribe()
	defer sub.Close()
	ids := start(t, room)
	old := room.View().Generation
	room.Disconnect(1, ids[1])
	if !room.View().Paused {
		t.Fatal("pause")
	}
	failed(t, room.Apply(0, ids[0], packet(t, room, Snapshot, 1, `{}`)))
	guest, e := room.Connect(1)
	must(t, e)
	if room.View().Paused {
		t.Fatal("resume")
	}
	failed(t, room.Apply(1, guest, Command{Type: Input, Round: 1, Generation: old, Seq: 1, Data: value(t, `{}`)}))
	must(t, room.Apply(0, ids[0], packet(t, room, Snapshot, 1, `{"tick":1}`)))
	seen := uint64(0)
	for {
		n, e := sub.TryRecv()
		if errors.Is(e, ErrEmpty) {
			break
		}
		must(t, e)
		if n.Event.Type == StateEvent {
			seen = n.Event.Room.Generation
		}
		if n.Event.Type == SnapshotEvent && n.Event.Generation != seen {
			t.Fatal("FIFO generation")
		}
	}
}
func TestQueueLagAndCancellation(t *testing.T) {
	_, _, _, room := fixture(t, Shooter, 0)
	sub, id, e := room.SubscribeAndConnect(0)
	must(t, e)
	defer sub.Close()
	for i := 0; i < 257; i++ {
		room.emit(All, Event{Type: PongEvent})
	}
	_, e = sub.TryRecv()
	var lag *LaggedError
	if !errors.As(e, &lag) || lag.Skipped != 2 {
		t.Fatal("lag", e)
	}
	for i := 0; i < 256; i++ {
		_, e = sub.TryRecv()
		must(t, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e = sub.Recv(ctx)
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	room.Disconnect(0, id)
}
func TestNameValidationPrecedesInviteLookup(t *testing.T) {
	r := NewRegistry()
	_, e := r.Join("missing", "bad", "")
	var v core.Error
	if !errors.As(e, &v) || v.Kind != core.Invalid {
		t.Fatal(e)
	}
	_, e = r.Join("missing", "bad", "valid")
	if !errors.As(e, &v) || v.Kind != core.Unauthorized {
		t.Fatal(e)
	}
}

func TestStrictTTLBoundariesAndPerDepartureGeneration(t *testing.T) {
	now := time.Now()
	r := NewRegistry(Options{Now: func() time.Time { return now }})
	h, e := r.Create("owner", "Host", Config{Kart, "meadow"})
	must(t, e)
	room, e := r.Get(h.RoomID)
	must(t, e)
	_, e = room.Connect(0)
	must(t, e)
	now = now.Add(600 * time.Second)
	_, e = r.Join(h.RoomID, *h.Invite, "At boundary")
	must(t, e)
	now = now.Add(time.Nanosecond)
	_, e = r.Join(h.RoomID, *h.Invite, "Past boundary")
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.Unauthorized {
		t.Fatal(e)
	}
	now = room.created.Add(time.Hour)
	room.Maintain(now)
	if room.View().Phase == Closed {
		t.Fatal("hour equality expired")
	}
	now = now.Add(time.Nanosecond)
	room.Maintain(now)
	if room.View().Phase != Closed {
		t.Fatal("hour expiry")
	}
	now = time.Now()
	r = NewRegistry(Options{Now: func() time.Time { return now }})
	h, e = r.Create("owner", "Host", Config{Kart, "meadow"})
	must(t, e)
	room, e = r.Get(h.RoomID)
	must(t, e)
	_, e = room.Connect(0)
	must(t, e)
	for i := 0; i < 2; i++ {
		_, e = r.Join(h.RoomID, *h.Invite, "Never connected")
		must(t, e)
	}
	generation := room.View().Generation
	now = now.Add(Grace)
	room.Maintain(now)
	if room.View().Members[1].Left {
		t.Fatal("grace equality expired")
	}
	now = now.Add(time.Nanosecond)
	room.Maintain(now)
	v := room.View()
	if !v.Members[1].Left || !v.Members[2].Left || v.Generation != generation+2 {
		t.Fatal("per-departure generation", v)
	}
}
func TestNameUnicodeAndValidationOrder(t *testing.T) {
	r := NewRegistry()
	h, e := r.Create("owner", " \u2003"+strings.Repeat("😀", 40)+"\u2003 ", Config{Shooter, "isle"})
	must(t, e)
	room, e := r.Get(h.RoomID)
	must(t, e)
	if room.View().Members[0].Name != strings.Repeat("😀", 40) {
		t.Fatal("unicode trim/count")
	}
	for _, name := range []string{strings.Repeat("😀", 41), "bad\nname", "\x7f"} {
		_, e = r.Create("other", name, Config{Shooter, "isle"})
		failed(t, e)
	}
	room.Close("closed")
	_, e = r.Join(h.RoomID, strings.Repeat("!", 43), "valid")
	var v core.Error
	if !errors.As(e, &v) || v.Kind != core.Conflict {
		t.Fatal("live before invite", e)
	}
}
func TestInvalidCommandsStillDebitSeparateRateBuckets(t *testing.T) {
	now := time.Now()
	r := NewRegistry(Options{Now: func() time.Time { return now }})
	h, e := r.Create("owner", "Host", Config{Shooter, "isle"})
	must(t, e)
	room, e := r.Get(h.RoomID)
	must(t, e)
	id, e := room.Connect(0)
	must(t, e)
	for i := 0; i < 90; i++ {
		e = room.Apply(0, id, Command{Type: Input})
		if e == nil || strings.Contains(e.Error(), RateLimited) {
			t.Fatal("early stream throttle", i, e)
		}
	}
	e = room.Apply(0, id, Command{Type: Input})
	if e == nil || !strings.Contains(e.Error(), RateLimited) {
		t.Fatal("stream debit")
	}
	for i := 0; i < 15; i++ {
		must(t, room.Apply(0, id, Command{Type: Ping}))
	}
	e = room.Apply(0, id, Command{Type: Ping})
	if e == nil || !strings.Contains(e.Error(), RateLimited) {
		t.Fatal("control debit")
	}
	now = now.Add(time.Second)
	must(t, room.Apply(0, id, Command{Type: Ping}))
}
func TestSerializedBoundaryUsesSourceBytesAndSafeSequence(t *testing.T) {
	_, _, _, room := fixture(t, Shooter, 1)
	ids := start(t, room)
	raw := `{"x":"` + strings.Repeat("<", 1016) + `"}`
	must(t, room.Apply(1, ids[1], packet(t, room, Input, 1, raw)))
	failed(t, room.Apply(1, ids[1], packet(t, room, Input, 2, `{"x":"`+strings.Repeat("<", 1017)+`"}`)))
	must(t, room.Apply(1, ids[1], packet(t, room, Input, 9007199254740991, `{}`)))
	failed(t, room.Apply(1, ids[1], packet(t, room, Input, 9007199254740992, `{}`)))
	failed(t, room.Apply(0, ids[0], packet(t, room, Snapshot, 1, `[]`)))
}
func TestFinishFIFOReplayAndImmutableViews(t *testing.T) {
	_, _, _, room := fixture(t, Shooter, 1)
	ids := start(t, room)
	a, b := room.Subscribe(), room.Subscribe()
	defer a.Close()
	defer b.Close()
	must(t, room.Apply(0, ids[0], finish(t, room)))
	n, e := a.TryRecv()
	must(t, e)
	if n.Event.Type != StateEvent || n.Event.Room.Phase != Finished {
		t.Fatal("state before finish")
	}
	n.Event.Room.Members[0].Name = "tampered"
	other, e := b.TryRecv()
	must(t, e)
	if other.Event.Room.Members[0].Name != "Host" || room.View().Members[0].Name != "Host" {
		t.Fatal("view mutation")
	}
	n, e = a.TryRecv()
	must(t, e)
	if n.Event.Type != FinishedEvent {
		t.Fatal("finish FIFO")
	}
	room.Disconnect(1, ids[1])
	for {
		_, e = a.TryRecv()
		if errors.Is(e, ErrEmpty) {
			break
		}
		must(t, e)
	}
	_, e = room.Connect(1)
	must(t, e)
	n, e = a.TryRecv()
	must(t, e)
	if n.Event.Type != StateEvent {
		t.Fatal("reconnect state")
	}
	n, e = a.TryRecv()
	must(t, e)
	if n.To != One(1) || n.Event.Type != FinishedEvent {
		t.Fatal("replay target")
	}
	v := room.View()
	v.Members[0].Name = "external"
	if room.View().Members[0].Name != "Host" {
		t.Fatal("owned view")
	}
}
func TestQueueUnsubscribeWakesAndNoSubscriberRetention(t *testing.T) {
	_, _, _, room := fixture(t, Shooter, 0)
	for i := 0; i < 300; i++ {
		room.emit(All, Event{Type: PongEvent})
	}
	sub := room.Subscribe()
	_, e := sub.TryRecv()
	if !errors.Is(e, ErrEmpty) {
		t.Fatal("retained before subscription", e)
	}
	done := make(chan error, 1)
	go func() { _, e := sub.Recv(context.Background()); done <- e }()
	sub.Close()
	select {
	case e := <-done:
		if !errors.Is(e, ErrClosed) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("unsubscribe failed to wake")
	}
}

func TestRematchDoesNotRefreshInviteAge(t *testing.T) {
	now := time.Now()
	r := NewRegistry(Options{Now: func() time.Time { return now }})
	h, e := r.Create("owner", "Host", Config{Shooter, "isle"})
	must(t, e)
	_, e = r.Join(h.RoomID, *h.Invite, "Guest")
	must(t, e)
	room, e := r.Get(h.RoomID)
	must(t, e)
	ids := start(t, room)
	created := room.created
	now = now.Add(601 * time.Second)
	must(t, room.Apply(0, ids[0], finish(t, room)))
	must(t, room.Apply(0, ids[0], Command{Type: Rematch}))
	if room.View().Round != 2 || !room.created.Equal(created) {
		t.Fatal("rematch refreshed age")
	}
	_, e = r.Join(h.RoomID, *h.Invite, "Late")
	var v core.Error
	if !errors.As(e, &v) || v.Kind != core.Unauthorized {
		t.Fatal("rematch revived expired invite", e)
	}
}

func TestSubscriptionReadinessDoesNotConsumeOrExpandQueue(t *testing.T) {
	_, _, _, room := fixture(t, Shooter, 0)
	sub := room.Subscribe()
	defer sub.Close()
	select {
	case <-sub.Ready():
		t.Fatal("empty ready")
	default:
	}
	for i := 0; i < 257; i++ {
		room.emit(All, Event{Type: PongEvent})
	}
	for i := 0; i < 3; i++ {
		select {
		case <-sub.Ready():
		default:
			t.Fatal("pending not ready")
		}
	}
	_, e := sub.TryRecv()
	var lag *LaggedError
	if !errors.As(e, &lag) || lag.Skipped != 1 {
		t.Fatal("readiness consumed or expanded ring", e)
	}
	sub.Close()
	select {
	case <-sub.Ready():
	default:
		t.Fatal("close not ready")
	}
}
