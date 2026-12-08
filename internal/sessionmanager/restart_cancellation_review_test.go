package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

// Only an explicit disposable /bin/sh runs. Ignore graceful termination so the
// request can be cancelled deterministically during the old child's real Wait.
func TestRestartCancellationDuringRetirementSettlesAndRetainsOwner(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   sessionmodel.Kind
		status sessionmodel.Status
	}{
		{"agent", sessionmodel.Agent, sessionmodel.Reconnectable},
		{"connection", sessionmodel.Connection, sessionmodel.Exited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, repo, sub, ws := fixture(t)
			clock := newOwnedPTYClock()
			defer clock.close()
			provider := "shell"
			spec := pty.CommandSpec{KillTimerSource: clock.timer, Program: "/bin/sh", Args: []string{"-c", "trap '' HUP TERM; printf 'retirement-ready\\n'; while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{{"HOME", m.options.Home}}}
			row, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: tc.kind, Provider: &provider, Meta: json.RawMessage(`{}`)}, &spec)
			if err != nil {
				t.Fatal(err)
			}
			old := m.LiveHandle(row.ID)
			eventually(t, "old child did not install signal traps", func() bool { return strings.Contains(string(old.Scrollback(20)), "retirement-ready") })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			replacement := pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "printf 'replacement-ready\\n'; while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{{"HOME", m.options.Home}}}
			go func() { _, err := m.Restart(ctx, row.ID, &replacement); done <- err }()
			eventually(t, "restart did not detach old generation", func() bool { return !m.IsLive(row.ID) })
			// The traps keep native Wait incomplete after detachment. Cancellation is
			// therefore during retirement, rather than before launch validation.
			if old.HasExited() {
				t.Fatal("old child exited before cancellation")
			}
			cancel()
			select {
			case err = <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("restart error=%v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("cancelled restart did not settle promptly")
			}
			s := m.slot(row.ID)
			s.lifecycle.Lock()
			retirement := s.retiring
			s.lifecycle.Unlock()
			if retirement == nil {
				t.Error("cancelled restart abandoned its original retirement owner")
			}
			if m.IsLive(row.ID) {
				t.Error("cancelled restart installed replacement generation")
			}
			stored, err := repo.Get(context.Background(), row.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Status != tc.status {
				t.Errorf("retired session status=%s, want %s", stored.Status, tc.status)
			}
			if tc.kind == sessionmodel.Agent {
				var stamp struct{ Reason string }
				if err := json.Unmarshal(metadata(stored.Meta)["suspended"], &stamp); err != nil || stamp.Reason != "respawn_failed" {
					t.Errorf("suspension stamp=%+v err=%v", stamp, err)
				}
			}
			seenStatus := false
			for {
				event, err := sub.TryRecv()
				if err != nil {
					break
				}
				if status, ok := event.(events.SessionStatus); ok && status.SessionID == row.ID && status.Status == tc.status {
					seenStatus = true
				}
			}
			if !seenStatus {
				t.Errorf("missing retired generation status event %s", tc.status)
			}
			// Cancellation and settlement above occurred while the real old child
			// was still alive. Now advance both exact source grace stages: TERM is
			// genuinely ignored and KILL genuinely ends the original native Wait.
			clock.advanceGrace(t)
			if old.HasExited() {
				t.Fatal("TERM was not ignored by the original child")
			}
			clock.advanceGrace(t)
			joinCtx, stopJoin := context.WithTimeout(context.Background(), 6*time.Second)
			defer stopJoin()
			if _, err := old.Wait(joinCtx); err != nil {
				t.Fatal("original native child not joined:", err)
			}
			if retirement != nil {
				select {
				case <-retirement:
				case <-joinCtx.Done():
					t.Fatal("original retirement owner never completed")
				}
			}
			m.observerTasks.Wait()
			stored, err = repo.Get(context.Background(), row.ID)
			if err != nil || stored.Status != tc.status {
				t.Errorf("superseded observer overwrote settlement: status=%s err=%v", stored.Status, err)
			}
			if _, err := m.Restart(context.Background(), row.ID, &replacement); err != nil {
				t.Fatal("retry restart:", err)
			}
			if next := m.LiveHandle(row.ID); next == nil || next == old {
				t.Fatal("retry failed to install a fresh generation")
			}
		})
	}
}
