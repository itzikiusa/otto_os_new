package sessionmanager

// Real observer confirmation on an explicit private PTY. Only the clock is
// controlled; the process tree, storage and bus remain the normal implementations.

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

func TestParityConfirmedInteractiveTurnPublishesAttention(t *testing.T) {
	m, repo, sub, ws := fixture(t)
	m.options.statusTickSource = make(chan time.Time)
	var observed atomic.Uint32
	m.options.turnProbe = func(ctx context.Context, handle *pty.Handle) turnProbeResult {
		result := probeTurnTree(ctx, handle)
		observed.Store(uint32(result))
		return result
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	row := shell(t, m, ws, "printf 'private-turn-ready\\n'; while IFS= read -r line; do :; done")
	h := m.LiveHandle(row.ID)
	slot := m.slot(row.ID)
	eventually(t, "private PTY did not produce initial output", func() bool {
		for _, line := range h.ScreenRows() {
			if line == "private-turn-ready" {
				return true
			}
		}
		return false
	})
	// Keep all launching confined to the fixture's explicit connection shell.
	// Only the private SQLite row is made interactive, so the real status path
	// sees an eligible agent without resolving any installed provider or profile.
	if err := repo.Pool().WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE sessions SET kind = ?, provider = ? WHERE id = ?", sessionmodel.Agent, "fixture-agent", row.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	row.Kind, row.Provider = sessionmodel.Agent, "fixture-agent"
	watch := newStatusWatch(h, false)
	output := h.LastOutputAt()
	m.statusTick(ctx, row, h, slot, watch, output)
	if watch.current != sessionmodel.Working {
		t.Fatalf("never established working: %s", watch.current)
	}
	idleAt := output.Add(workingWindow)
	m.statusTick(ctx, row, h, slot, watch, idleAt)
	if watch.current != sessionmodel.Idle || watch.pending == nil {
		t.Fatalf("never armed confirmation from the actual idle boundary: %s", watch.current)
	}
	// Forty-five seconds is the documented Rust confirmation default. This is
	// fake observer time; the test never sleeps through the confirmation window.
	m.statusTick(ctx, row, h, slot, watch, idleAt.Add(45*time.Second))
	if result := turnProbeResult(observed.Load()); result != turnQuiet {
		t.Fatalf("owned private PTY was not confirmed quiet: %v", result)
	}
	m.statusTick(ctx, row, h, slot, watch, idleAt.Add(47*time.Second))
	published := 0
	for {
		event, err := sub.TryRecv()
		if errors.Is(err, events.ErrEmpty) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if attention, ok := event.(events.SessionAttention); ok && attention.Reason == "turn_end" {
			if attention.SessionID != row.ID || attention.WorkspaceID != row.WorkspaceID {
				t.Fatal("confirmed turn changed attention authority")
			}
			published++
		}
	}
	if published != 1 {
		t.Fatalf("confirmed owned turn published %d attention events, want one", published)
	}
}
