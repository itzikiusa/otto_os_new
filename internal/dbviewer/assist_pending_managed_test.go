package dbviewer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/identity"
)

// This fixture launches only the existing private managed PTY helper. It is an
// explicitly gated coordinator test, never a real provider or browser probe.
func TestAssistantCloseJoinsPendingFirstTurnWithoutPublishingQueryKey(t *testing.T) {
	a, db, connection, bus := assistantFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	alice := mustValue(identity.New(db.pool).Get(ctx, "alice"))
	sub := bus.Subscribe()
	defer sub.Close()
	finished := make(chan error, 1)
	go func() {
		_, err := a.Turn(ctx, connection, alice, AssistRequest{Question: "HANG pending close", Provider: testPtr("fixture")})
		finished <- err
	}()
	var started events.DbAssistSessionStarted
	for started.SessionID == "" {
		event, err := sub.Recv(ctx)
		mustOK(t, err)
		if value, ok := event.(events.DbAssistSessionStarted); ok {
			started = value
		}
	}
	original := a.o.Manager.LiveHandle(started.SessionID)
	if original == nil {
		t.Fatal("missing original PTY fixture handle")
	}
	if _, ok := a.registry.lookup(started.AssistID); ok {
		t.Fatal("query key published during pending Turn")
	}
	mustOK(t, a.CloseAssist(ctx, connection, started.AssistID, alice))
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("closed first turn succeeded")
		}
	case <-ctx.Done():
		t.Fatal("original Turn did not return after joined DELETE")
	}
	if _, err := original.Wait(ctx); err != nil {
		t.Fatal("original process wait not joined", err)
	}
	if original.Holder() != nil {
		owned, err := original.WaitHolderShutdown(ctx)
		if !owned || err != nil {
			t.Fatal("original holder not joined", owned, err)
		}
	}
	if _, ok := a.registry.lookup(started.AssistID); ok {
		t.Fatal("closed Turn reinserted query key")
	}
	if _, err := os.Stat(filepath.Join(a.o.DataDir, "db_assist", started.AssistID)); !os.IsNotExist(err) {
		t.Fatal("scratch cleanup was not after original join", err)
	}
}
