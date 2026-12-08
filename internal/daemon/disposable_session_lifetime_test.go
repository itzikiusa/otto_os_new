//go:build (darwin || linux) && cgo

package daemon

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"testing"
	"time"

	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
)

const disposableDaemonHolderHelper = "^TestDisposableDaemonHolderProcessHelper$"

func TestDisposableDaemonHolderProcessHelper(t *testing.T) {
	if flag.Lookup("test.run").Value.String() != disposableDaemonHolderHelper || os.Getenv(pty.HolderEnv) != "1" {
		return
	}
	os.Exit(pty.RunHolderFromStdin())
}

func TestDisposableDaemonCloseUsesPermanentRetirementWithoutHTTPQuiesce(t *testing.T) {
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
			// No kill endpoint or quiesce callback runs before the owner closes.
			f.app.Close()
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
