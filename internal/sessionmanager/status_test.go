package sessionmanager

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

func TestRealStatusObserverWorkingIdleAndOutputResumesWorking(t *testing.T) {
	t.Parallel()
	m, repo, sub, ws := fixture(t)
	clock := newOwnedPTYClock()
	defer clock.close()
	ticks := make(chan time.Time)
	m.options.statusTickSource = ticks
	drive := func(now time.Time) {
		t.Helper()
		select {
		case ticks <- now:
		case <-time.After(5 * time.Second):
			t.Fatal("owned observer did not receive tick")
		}
	}
	provider := "fixture-shell"
	row, createErr := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, Meta: []byte(`{"pty_cols":100,"pty_rows":30}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "printf 'ready\\n'; while IFS= read -r line; do printf 'reply:%s\\n' \"$line\"; done"}, CWD: &ws.RootPath, Env: [][2]string{{"HOME", ws.RootPath}}, NowSource: clock.current, KillTimerSource: clock.timer})
	if createErr != nil {
		t.Fatal(createErr)
	}
	await := func(want sessionmodel.Status) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
		defer cancel()
		for {
			event, e := sub.Recv(ctx)
			if e != nil {
				t.Fatalf("no real %s transition: %v", want, e)
			}
			if status, ok := event.(events.SessionStatus); ok && status.SessionID == row.ID && status.Status == want {
				stored, e := repo.Get(ctx, row.ID)
				if e != nil || stored.Status != want {
					t.Fatalf("event not backed by persistence: %#v %v", stored, e)
				}
				return
			}
		}
	}
	h := m.LiveHandle(row.ID)
	eventually(t, "actual initial PTY output not read", func() bool { return h.OutputRevision() > 0 && strings.Contains(string(h.Scrollback(20)), "ready") })
	output := h.LastOutputAt()
	drive(output)
	await(sessionmodel.Working)
	// Two received ticks acknowledge completion of the first non-transition.
	// This tests the original five-second boundary without waiting for wall time.
	nearBoundary := clock.advance(workingWindow - time.Nanosecond)
	drive(nearBoundary)
	drive(nearBoundary)
	before, err := repo.Get(context.Background(), row.ID)
	if err != nil || before.Status != sessionmodel.Working {
		t.Fatalf("working window ended early: %#v %v", before, err)
	}
	drive(clock.advance(time.Nanosecond))
	await(sessionmodel.Idle)
	revision := h.OutputRevision()
	clock.advance(time.Millisecond)
	if e := m.Input(context.Background(), row.ID, []byte("fixture-input\n")); e != nil {
		t.Fatal(e)
	}
	eventually(t, "actual reply output not read", func() bool {
		return h.OutputRevision() > revision && strings.Contains(string(h.Scrollback(20)), "reply:fixture-input")
	})
	drive(clock.current())
	await(sessionmodel.Working)
}

func TestSourceStatusTickAdoptedQuietHistoryAndBusyLifecycleRules(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	// This test drives statusTick directly. Let the actual observer perform its
	// one immediate startup tick, then stop its source before the direct ticks.
	// DB Working alone can be visible before that observer releases lifecycle.
	stoppedTicks := make(chan time.Time)
	close(stoppedTicks)
	m.options.statusTickSource = stoppedTicks
	ctx := context.Background()
	row := shell(t, m, ws, "printf 'ready\\n'; while IFS= read -r line; do :; done")
	handle := m.LiveHandle(row.ID)
	slot := m.slot(row.ID)
	eventually(t, "fixture status clock not ready", func() bool {
		stored, e := repo.Get(ctx, row.ID)
		return e == nil && stored.Status == sessionmodel.Working && slices.Contains(handle.ScreenRows(), "ready")
	})
	// The observed Working row proves the immediate observer already acquired
	// lifecycle. Joining that owner here waits for its complete startup write;
	// the closed source prevents a competing wall-clock observation afterwards.
	slot.lifecycle.Lock()
	slot.lifecycle.Unlock()
	before, e := repo.Get(ctx, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	adopted := newStatusWatch(handle, true)
	m.statusTick(ctx, row, handle, slot, adopted, handle.LastOutputAt().Add(workingWindow))
	after, e := repo.Get(ctx, row.ID)
	if e != nil || after.Status != sessionmodel.Idle || !after.LastActiveAt.Equal(before.LastActiveAt) {
		t.Fatalf("quiet adoption tick became activity: before=%#v after=%#v %v", before, after, e)
	}
	oldOutput := handle.LastOutputAt()
	// The source output clock is millisecond-granular; make this a later chunk.
	time.Sleep(2 * time.Millisecond)
	if e := m.Input(ctx, row.ID, []byte("after-adoption\n")); e != nil {
		t.Fatal(e)
	}
	eventually(t, "adopted fixture produced no new output", func() bool { return handle.LastOutputAt().After(oldOutput) })
	m.statusTick(ctx, row, handle, slot, adopted, time.Now())
	engaged, e := repo.Get(ctx, row.ID)
	if e != nil || adopted.adoptedQuietAt != nil || !engaged.LastActiveAt.After(before.LastActiveAt) {
		t.Fatalf("new adopted output failed to resume activity: %#v %v", engaged, e)
	}
	watch := newStatusWatch(handle, false)
	now := time.Now()
	m.statusTick(ctx, row, handle, slot, watch, now)
	m.statusTick(ctx, row, handle, slot, watch, now.Add(unviewedHistoryAfter))
	if cap := handle.EmulatorStats().ScrollbackCap; cap != pty.UnviewedScrollbackLines {
		t.Fatalf("unviewed cap=%d", cap)
	}
	attached := m.Attach(row.ID)
	if cap := handle.EmulatorStats().ScrollbackCap; cap != pty.EmulatorScrollbackLines {
		t.Fatalf("attach did not restore cap: %d", cap)
	}
	m.statusTick(ctx, row, handle, slot, watch, now.Add(unviewedHistoryAfter+time.Minute))
	attached.Close()
	m.statusTick(ctx, row, handle, slot, watch, now.Add(unviewedHistoryAfter+2*time.Minute))
	if cap := handle.EmulatorStats().ScrollbackCap; cap != pty.EmulatorScrollbackLines {
		t.Fatalf("old detached deadline was reused: %d", cap)
	}
	slot.lifecycle.Lock()
	done := make(chan struct{})
	busy := newStatusWatch(handle, false)
	go func() { m.statusTick(ctx, row, handle, slot, busy, handle.LastOutputAt()); close(done) }()
	blocked := false
	select {
	case <-done:
	case <-time.After(time.Second):
		blocked = true
	}
	slot.lifecycle.Unlock()
	<-done
	if blocked || busy.current != sessionmodel.Running {
		t.Fatal("busy status tick blocked or consumed the transition instead of retrying later")
	}
}

func TestStaleStatusTickCannotOverwriteReplacement(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	row := shell(t, m, ws, "while IFS= read -r line; do :; done")
	old := m.LiveHandle(row.ID)
	slot := m.slot(row.ID)
	stale := newStatusWatch(old, false)
	spec := pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{}}
	if _, e := m.Restart(ctx, row.ID, &spec); e != nil {
		t.Fatal(e)
	}
	m.statusTick(ctx, row, old, slot, stale, time.Now().Add(time.Hour))
	after, e := repo.Get(ctx, row.ID)
	if e != nil || after.Status == sessionmodel.Idle || m.LiveHandle(row.ID) == old || stale.current != sessionmodel.Running {
		t.Fatalf("stale tick overwrote replacement: %#v %v", after, e)
	}
}
