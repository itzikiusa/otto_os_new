package backgroundstate

import (
	"context"
	"errors"
	"otto/internal/desktop/bridge"
	"testing"
)

func TestBackgroundRevokeFencesCallbacksAndSnapshotBeforeRebind(t *testing.T) {
	source := &fakeSource{initial: bridge.WindowBackgroundState{Visible: true, Revision: 1}}
	events := make(chan delivery, 8)
	service := New(source, func(_ context.Context, target bridge.EventTarget, state bridge.WindowBackgroundState) error {
		events <- delivery{target, state}
		return nil
	})
	defer service.Close(context.Background())
	first := bridge.EventTarget{ViewID: 1, Generation: 1}
	if err := service.Bind(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	next(t, events)
	stale := source.callback(0)
	service.Revoke(first)
	stale(bridge.WindowBackgroundState{Visible: true, Revision: 100})
	quiet(t, events)
	if _, err := service.Snapshot(first); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatalf("revoked snapshot available: %v", err)
	}
	replacement := bridge.EventTarget{ViewID: 1, Generation: 2}
	if err := service.Bind(context.Background(), replacement); err != nil {
		t.Fatal(err)
	}
	if event := next(t, events); event.target != replacement || event.snapshot.Revision != 1 {
		t.Fatalf("replacement reused old epoch/revision: %#v", event)
	}
	service.Revoke(first)
	if snapshot, err := service.Snapshot(replacement); err != nil || snapshot.Revision != 1 {
		t.Fatalf("late old revoke froze newer document: %#v %v", snapshot, err)
	}
}
