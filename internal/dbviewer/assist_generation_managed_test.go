package dbviewer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/pty"
)

func TestAssistantPendingCloseRefusesExternalReplacementAndRetainsEvidence(t *testing.T) {
	a, db, connection, bus := assistantFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	user := mustValue(identity.New(db.pool).Get(ctx, "alice"))
	sub := bus.Subscribe()
	defer sub.Close()
	done := make(chan error, 1)
	go func() {
		_, err := a.Turn(ctx, connection, user, AssistRequest{Question: "HANG original owner", Provider: testPtr("fixture")})
		done <- err
	}()
	var started events.DbAssistSessionStarted
	for started.SessionID == "" {
		event, err := sub.Recv(ctx)
		mustOK(t, err)
		if value, ok := event.(events.DbAssistSessionStarted); ok {
			started = value
		}
	}
	cwd := filepath.Join(a.o.DataDir, "db_assist", started.AssistID)
	_, err := a.o.Manager.Restart(ctx, started.SessionID, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &cwd, Env: [][2]string{{"HOME", a.o.Home}}})
	mustOK(t, err)
	replacement := a.o.Manager.LiveHandle(started.SessionID)
	if replacement == nil {
		t.Fatal("actual replacement absent")
	}
	err = a.CloseAssist(ctx, connection, started.AssistID, user)
	assertErrorKind(t, err, core.Conflict, "generation")
	if replacement.HasExited() || a.o.Manager.LiveHandle(started.SessionID) != replacement {
		t.Fatal("stale Close killed replacement")
	}
	if _, err = os.Stat(cwd); err != nil {
		t.Fatal("unproved replacement directory removed", err)
	}
	a.registry.mu.Lock()
	retained := a.registry.pending[started.AssistID] != nil
	a.registry.mu.Unlock()
	if !retained {
		t.Fatal("replacement conflict evidence lost")
	}
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("closed original turn succeeded")
		}
	case <-ctx.Done():
		t.Fatal("original turn not joined")
	}
}
