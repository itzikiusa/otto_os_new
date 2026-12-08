package sessionmanager

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/events"
)

func TestGridWatchReportsRealSizeAttachedOwnerAndCoalescesLatest(t *testing.T) {
	m, _, _, ws := fixture(t)
	s := shell(t, m, ws, "while IFS= read -r line; do :; done")
	watch := m.GridWatch(s.ID)
	defer watch.Close()
	if g := watch.Current(); g.Cols != 100 || g.Rows != 30 || g.Owner != nil {
		t.Fatalf("initial grid=%+v", g)
	}
	a := m.Attach(s.ID)
	m.NoteInputAuthority(s.ID, a.ConnID())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	g, err := watch.Changed(ctx)
	if err != nil || g.Owner == nil || *g.Owner != a.ConnID() {
		t.Fatalf("owned grid=%+v %v", g, err)
	}
	// A returned pointer is an owned value, never authority storage.
	*g.Owner = 999
	if !m.MayResize(s.ID, a.ConnID()) {
		t.Fatal("grid caller mutated owner")
	}
	if err = m.Resize(ctx, s.ID, 110, 35); err != nil {
		t.Fatal(err)
	}
	if err = m.Resize(ctx, s.ID, 120, 40); err != nil {
		t.Fatal(err)
	}
	g, err = watch.Changed(ctx)
	if err != nil || g.Cols != 120 || g.Rows != 40 {
		t.Fatalf("latest grid=%+v %v", g, err)
	}
	a.Close()
	g, err = watch.Changed(ctx)
	if err != nil || g.Owner != nil || g.Cols != 120 {
		t.Fatalf("detached visible owner=%+v %v", g, err)
	}
	if m.MayResize(s.ID, 999) {
		t.Fatal("hidden detached owner lost sticky authority")
	}
	watch.Close()
	if _, err = watch.Changed(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("closed watch=%v", err)
	}
}

func TestTurnHoldsAndEvictionAreIndependentPerViewerAndSession(t *testing.T) {
	m, _, _, _ := fixture(t)
	a, b, other := m.EvictSignal("one"), m.EvictSignal("one"), m.EvictSignal("two")
	defer a.Close()
	defer b.Close()
	defer other.Close()
	hold := m.HoldForTurn("one")
	if !m.EngineTurnOpen("one") || !m.IsWatched("one") {
		t.Fatal("engine hold not watched")
	}
	hold.Close()
	hold.Close()
	if m.EngineTurnOpen("one") || m.IsWatched("one") {
		t.Fatal("released engine hold pins session")
	}
	m.Evict("one")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := a.Recv(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.Recv(ctx); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if err := other.Recv(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unrelated eviction=%v", err)
	}
	a.Close()
	if err := a.Recv(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("closed eviction=%v", err)
	}
}

func TestRoomGuestCannotBeOverriddenByPassiveHumanTraffic(t *testing.T) {
	m, _, _, ws := fixture(t)
	s := shell(t, m, ws, "while IFS= read -r line; do :; done")
	ctx := context.Background()
	if err := m.BeginRoomAuthority(ctx, s.ID, "room", "owner", "host"); err != nil {
		t.Fatal(err)
	}
	guest := "guest"
	epoch, err := m.SetRoomDriver(ctx, s.ID, "room", &guest)
	if err != nil {
		t.Fatal(err)
	}
	requireAuthorityError(t, m.HumanResize(ctx, s.ID, "owner", false, 80, 24), core.Forbidden, "another room participant controls input")
	requireAuthorityError(t, m.HumanInput(ctx, s.ID, "owner", false, false, []byte("passive")), core.Forbidden, "another room participant controls input")
	requireAuthorityError(t, m.HumanInput(ctx, s.ID, "owner", true, true, []byte("scoped")), core.Forbidden, "session input is controlled by its room host")
	if err = m.RoomResize(ctx, s.ID, "room", "guest", epoch, 90, 25); err != nil {
		t.Fatal(err)
	}
	if err = m.HumanInput(ctx, s.ID, "owner", false, true, []byte("host\n")); err != nil {
		t.Fatal(err)
	}
	requireAuthorityError(t, m.RoomInput(ctx, s.ID, "room", "guest", epoch, []byte("stale\n")), core.Forbidden, "terminal control changed; request control again")
}

func TestEvictionMatchesSourceEightSignalRingLag(t *testing.T) {
	m, _, _, _ := fixture(t)
	sub := m.EvictSignal("one")
	defer sub.Close()
	for range 9 {
		m.Evict("one")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var lag *events.LaggedError
	if err := sub.Recv(ctx); !errors.As(err, &lag) || lag.Skipped != 1 {
		t.Fatalf("nine source signals must lag by one: %v", err)
	}
	for range 8 {
		if err := sub.Recv(ctx); err != nil {
			t.Fatal(err)
		}
	}
	short, stop := context.WithTimeout(ctx, 10*time.Millisecond)
	defer stop()
	if err := sub.Recv(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ring retained extra signal: %v", err)
	}
}
