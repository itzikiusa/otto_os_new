package uibridge

import (
	"context"
	"errors"
	"otto/internal/events"
	"testing"
	"time"
)

func TestActualSessionRemovedEventCancelsOnlyItsUICommands(t *testing.T) {
	b := fixtureBridge(t)
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	stop, e := b.WatchSessionRemovals(context.Background(), bus)
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	c, conn := helloConn(t, b)
	defer c.Unregister()
	id, rx, e := b.sendCommand(conn, session(), "db_run_query", nil, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	_ = frame(t, c)
	if _, e := bus.Publish(events.SessionRemoved{SessionID: "other", WorkspaceID: "ws"}); e != nil {
		t.Fatal(e)
	}
	if _, e := bus.Publish(events.SessionRemoved{SessionID: "s1", WorkspaceID: "ws"}); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, e = b.awaitOutcome(ctx, id, rx)
	var ui UIError
	if !errors.As(e, &ui) || ui.Code != "cancelled_by_user" || ui.Message != "the session was removed" {
		t.Fatal(e)
	}
	cancelFrame := frame(t, c)
	if reason, _ := cancelFrame.Get("reason"); reason != "session_removed" {
		t.Fatal(reason)
	}
	stop()
	stop()
}
func TestSessionWatchStopsAndJoinsOnCallerLifetime(t *testing.T) {
	b := fixtureBridge(t)
	bus, e := events.NewBus(1)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	ctx, cancel := context.WithCancel(context.Background())
	stop, e := b.WatchSessionRemovals(ctx, bus)
	if e != nil {
		t.Fatal(e)
	}
	cancel()
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("session watcher not reaped")
	}
}
