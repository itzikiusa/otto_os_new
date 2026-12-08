//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

const managerHolderHelper = "^TestManagerHolderProcessHelper$"

func TestManagerHolderProcessHelper(t *testing.T) {
	if flag.Lookup("test.run").Value.String() != managerHolderHelper || os.Getenv(pty.HolderEnv) != "1" {
		return
	}
	os.Exit(pty.RunHolderFromStdin())
}
func managerHolderConfig(t *testing.T) pty.HolderConfig {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	dir, e := managerHolderSocketDirectory(os.MkdirTemp, os.Remove)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	cfg := pty.NewHolderConfig(dir, pty.HolderLauncher{Program: exe, Args: []string{"-test.run=" + managerHolderHelper}})
	cfg.OrphanTTL = time.Hour
	cfg.ExitLinger = time.Minute
	return cfg
}
func TestActualHeldSessionRestartRestoresSameProcessHistoryTokenAndActivityClock(t *testing.T) {
	t.Parallel()
	for _, canceled := range []bool{false, true} {
		name := "normal"
		if canceled {
			name = "canceled"
		}
		t.Run(name, func(t *testing.T) {
			m, repo, _, ws := fixture(t)
			cfg := managerHolderConfig(t)
			m.options.Holders = &cfg
			provider := "fixture-held"
			s, e := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "printf 'original-screen\\n'; while IFS= read -r line; do printf 'got:%s\\n' \"$line\"; done"}, CWD: &ws.RootPath, Env: [][2]string{}})
			if e != nil {
				t.Fatal(e)
			}
			old := m.LiveHandle(s.ID)
			if old == nil || old.Holder() == nil {
				t.Fatal("user-started real session did not enter holder")
			}
			socket := old.HolderSocket()
			t.Cleanup(func() { _ = pty.TerminateHolder(socket); _ = old.Close() })
			// Capture the restart baseline after the real initial status task has
			// committed. Seeing PTY bytes alone does not join that async write.
			eventually(t, "original output not captured", func() bool {
				if !strings.Contains(string(old.Scrollback(100)), "original-screen") {
					return false
				}
				initial, e := repo.Get(context.Background(), s.ID)
				return e == nil && initial.Status == sessionmodel.Working
			})
			token := m.ingestTokens[s.ID]
			row, e := repo.Get(context.Background(), s.ID)
			if e != nil {
				t.Fatal(e)
			}
			shutdownCtx := context.Background()
			if canceled {
				var cancel context.CancelFunc
				shutdownCtx, cancel = context.WithCancel(shutdownCtx)
				cancel()
			}
			killed, kept, e := m.ShutdownForRestart(shutdownCtx)
			if e != nil || killed != 0 || kept != 1 {
				t.Fatalf("restart shutdown=%d %d %v", killed, kept, e)
			}
			if m.IsLive(s.ID) || old.HasExited() {
				t.Fatal("restart killed held process or left it tracked")
			}
			if adopted := m.AdoptHolders(context.Background()); len(adopted) != 0 {
				t.Fatalf("permanently stopped manager adopted %v", adopted)
			}
			next := New(repo, m.events, m.providers, m.options)
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				_, _ = next.ShutdownAll(ctx)
			})
			summary, e := next.RestoreAll(context.Background())
			if e != nil || summary.KeptRunning != 1 || summary.Suspended != 0 {
				t.Fatalf("restore=%+v %v", summary, e)
			}
			live := next.LiveHandle(s.ID)
			if live == nil || live.Holder() == nil || live.Holder().ChildPID == nil || old.Holder().ChildPID == nil || *live.Holder().ChildPID != *old.Holder().ChildPID {
				t.Fatal("adoption started a different child")
			}
			if !next.VerifyIngestToken(s.ID, token) {
				t.Fatal("adoption did not restore the existing child's ingest token")
			}
			after, e := repo.Get(context.Background(), s.ID)
			if e != nil || !after.LastActiveAt.Equal(row.LastActiveAt) || (after.Status != sessionmodel.Running && after.Status != sessionmodel.Working && after.Status != sessionmodel.Idle) {
				t.Fatalf("adoption became activity: before=%+v after=%+v %v", row, after, e)
			}
			if e = next.Input(context.Background(), s.ID, []byte("after-restart\n")); e != nil {
				t.Fatal(e)
			}
			eventually(t, "adopted child did not receive real input", func() bool { return strings.Contains(string(live.Scrollback(100)), "got:after-restart") })
		})
	}

}

func TestEngineOwnedSessionsNeverUseHolderAndFailedHolderFallsBackToActualLocalPTY(t *testing.T) {
	t.Parallel()
	m, _, _, ws := fixture(t)
	cfg := managerHolderConfig(t)
	cfg.Launcher.Program = "/bin/false"
	m.options.Holders = &cfg
	provider := "fixture"
	for _, raw := range []string{`{"source":"review"}`, `{"work":{"origin":"workflow"}}`, `{}`} {
		s, e := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(raw)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{}})
		if e != nil {
			t.Fatal(e)
		}
		h := m.LiveHandle(s.ID)
		if h == nil || h.Holder() != nil || h.PID() <= 0 {
			t.Fatalf("holder failure/engine path failed actual local fallback: %+v", s)
		}
	}
}
