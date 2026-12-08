//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

// No API quiesce is called: this models controller EOF before the browser's
// before-stop callback can issue /app/kill-sessions. Real holders remain enabled.
func TestDisposableFinalShutdownRetiresRealHolderWithoutHTTPQuiesce(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		name := "normal"
		if canceled {
			name = "canceled"
		}
		t.Run(name, func(t *testing.T) {
			m, _, _, ws := fixture(t)
			cfg := managerHolderConfig(t)
			m.options.Holders = &cfg
			provider := "fixture-owned-final-exit"
			row, err := m.Create(context.Background(), ws, "owner", CreateRequest{
				Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{}`),
			}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{}})
			if err != nil {
				t.Fatal(err)
			}
			handle := m.LiveHandle(row.ID)
			if handle == nil {
				t.Fatal("fixture has no original handle")
			}
			socket := handle.HolderSocket()
			done := handle.HolderChildDone()
			// Capture cleanup immediately, before any assertion about the helper.
			// This explicitly retires the expected RED's original fixture socket.
			t.Cleanup(func() {
				if socket != "" {
					_ = pty.TerminateHolder(socket)
				}
				_ = handle.Kill()
				_ = handle.Close()
				if done != nil {
					select {
					case <-done:
					case <-time.After(8 * time.Second):
						t.Error("original holder child did not join during fixture cleanup")
					}
				}
			})
			if handle.Holder() == nil || done == nil {
				t.Fatal("test requires actual owned holder, not in-process fallback")
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if canceled {
				cancel()
			}
			killed, err := m.ShutdownAndRetire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			default:
				t.Error("final shutdown returned without joining the original holder child")
			}
			if _, err := os.Lstat(socket); !os.IsNotExist(err) {
				t.Errorf("holder socket survived final shutdown: %v", err)
			}
			if killed != 1 || m.IsLive(row.ID) {
				t.Errorf("final shutdown preserved disposable child: killed=%d live=%v", killed, m.IsLive(row.ID))
			}
			if err := m.refuse(); err == nil {
				t.Error("permanently retired manager reopened process admission")
			}
			if _, err := m.ShutdownAndRetire(context.Background()); err != nil {
				t.Fatalf("repeat final shutdown: %v", err)
			}
		})
	}
}

func TestDisposableFinalShutdownRetiresHolderAfterPersistedRowDisappears(t *testing.T) {
	m, repo, _, ws := fixture(t)
	cfg := managerHolderConfig(t)
	m.options.Holders = &cfg
	provider := "fixture-owned-final-exit"
	row, err := m.Create(context.Background(), ws, "owner", CreateRequest{
		Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{}`),
	}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{}})
	if err != nil {
		t.Fatal(err)
	}
	handle := m.LiveHandle(row.ID)
	if handle == nil {
		t.Fatal("fixture has no original handle")
	}
	socket, done := handle.HolderSocket(), handle.HolderChildDone()
	t.Cleanup(func() {
		if socket != "" {
			_ = pty.TerminateHolder(socket)
		}
		_ = handle.Kill()
		_ = handle.Close()
		if done != nil {
			select {
			case <-done:
			case <-time.After(8 * time.Second):
				t.Error("original holder child did not join during fixture cleanup")
			}
		}
	})
	if handle.Holder() == nil || done == nil {
		t.Fatal("test requires actual owned holder")
	}
	if err := repo.Delete(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	if killed, err := m.ShutdownAndRetire(context.Background()); err != nil || killed != 1 {
		t.Errorf("retirement depended on persisted row: killed=%d err=%v", killed, err)
	}
	select {
	case <-done:
	default:
		t.Error("original holder wait not complete")
	}
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Errorf("orphan holder socket remains: %v", err)
	}
}
