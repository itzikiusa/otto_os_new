//go:build (darwin || linux) && cgo

package daemon

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"otto/internal/activityrepo"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestDisposableFailedEarlierOwnerCloseRetiresProcessesButRetainsBorrowers(t *testing.T) {
	t.Parallel()
	for _, retire := range []bool{false, true} {
		name := "production-restart"
		if retire {
			name = "disposable-final-exit"
		}
		t.Run(name, func(t *testing.T) {
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			dir, err := os.MkdirTemp("/tmp", "otto-disp-holder-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			cfg := pty.NewHolderConfig(dir, pty.HolderLauncher{Program: exe, Args: []string{"-test.run=" + disposableDaemonHolderHelper}})
			home := t.TempDir()
			f := integrated(t, func(_ *state.Store, o *BootOptions) {
				o.Home = func() (string, bool) { return home, true }
				o.SessionHolders = func(string) (*pty.HolderConfig, error) { return &cfg, nil }
				o.RetireSessionsOnClose = retire
			})
			user, _ := seedAccount(t, f, "disposable-close-owner", true)
			ws, err := workspaces.New(f.store).Create(context.Background(), "Disposable lifecycle fixture", home, user.ID)
			if err != nil {
				t.Fatal(err)
			}
			provider := "shell"
			row, err := f.app.sessions.Create(context.Background(), ws, user.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &home, Env: [][2]string{}})
			if err != nil {
				t.Fatal(err)
			}
			handle := f.app.sessions.LiveHandle(row.ID)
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
						t.Error("original holder wait did not join in cleanup")
					}
				}
			})
			if handle.Holder() == nil || done == nil {
				t.Fatal("actual owned holder required")
			}
			// A failed earlier owner must retain the shared Manager/store,
			// while the disposable owner's processes are independently retired.
			var sessionsClosed, eventsClosed, assetsClosed int
			originalStop, originalEvents, originalAssets := f.app.stopSessions, f.app.closeEvents, f.app.closeAssets
			f.app.stopSessions = func() {
				sessionsClosed++
				if originalStop != nil {
					originalStop()
				}
			}
			f.app.closeEvents = func() {
				eventsClosed++
				if originalEvents != nil {
					originalEvents()
				}
			}
			f.app.closeAssets = func() {
				assetsClosed++
				if originalAssets != nil {
					originalAssets()
				}
			}
			if f.app.closeWithIngress(func() bool { return false }) {
				t.Fatal("failed earlier owner acquired joined receipt")
			}
			if sessionsClosed != 0 || eventsClosed != 0 || assetsClosed != 0 {
				t.Fatalf("failed owner released borrowed dependencies early: sessions=%d events=%d assets=%d", sessionsClosed, eventsClosed, assetsClosed)
			}
			if err := f.store.Reader.Ping(); err != nil {
				t.Fatalf("failed owner lost borrowed store: %v", err)
			}
			// A process-only fallback must leave borrowed manager services live.
			// Full ShutdownAndRetire would incorrectly close this activity admission.
			const borrowedMessage = "borrower-still-draining-after-owner-close-failure"
			f.app.sessions.RecordUserMessage(context.Background(), row.ID, borrowedMessage)
			activity := activityrepo.New(f.store)
			deadline := time.Now().Add(3 * time.Second)
			for {
				trail, err := activity.ListTrail(context.Background(), row.ID, -1)
				found := false
				for _, event := range trail {
					if event.Summary == borrowedMessage {
						found = true
					}
				}
				if err == nil && found {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("failed owner closed borrowed activity admission: %v", err)
				}
				time.Sleep(5 * time.Millisecond)
			}
			if retire {
				select {
				case <-done:
				default:
					t.Error("daemon final close did not join original holder")
				}
				if _, err := os.Lstat(socket); !os.IsNotExist(err) {
					t.Errorf("disposable holder socket survived: %v", err)
				}
			} else {
				select {
				case <-done:
					t.Error("default daemon restart retired persistent holder")
				default:
				}
				if _, err := os.Lstat(socket); err != nil {
					t.Errorf("production restart lost persistent holder socket: %v", err)
				}
			}
		})
	}
}
