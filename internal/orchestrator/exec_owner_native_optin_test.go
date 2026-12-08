//go:build darwin || linux

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"otto/internal/processidentity"
)

type cliNativeIdentity struct {
	PID, Group int
	Birth      processidentity.Birth
}

func cliNativeRecord(path string) error {
	inspector, err := processidentity.NewInspector()
	if err != nil {
		return err
	}
	basic, err := inspector.InspectBasic(context.Background(), processidentity.PID(os.Getpid()))
	if err != nil {
		return err
	}
	if basic == nil {
		return errors.New("private CLI self identity unavailable")
	}
	raw, err := json.Marshal(cliNativeIdentity{PID: os.Getpid(), Group: syscall.Getpgrp(), Birth: basic.Birth})
	if err != nil {
		return err
	}
	if err = os.WriteFile(path+".pending", raw, 0600); err != nil {
		return err
	}
	return os.Rename(path+".pending", path)
}
func cliNativeAwait(path string, deadline time.Duration) error {
	until := time.Now().Add(deadline)
	for time.Now().Before(until) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return fmt.Errorf("private CLI fixture readiness timeout: %s", filepath.Base(path))
}
func cliNativeRead(path string) (cliNativeIdentity, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return cliNativeIdentity{}, err
	}
	var identity cliNativeIdentity
	if err = json.Unmarshal(raw, &identity); err != nil {
		return identity, err
	}
	if identity.PID <= 0 || identity.Group <= 0 {
		return identity, errors.New("private CLI identity incomplete")
	}
	return identity, nil
}

// This disposable private executable never calls an installed provider. A
// surviving normal-background role owns a cooperative stop-file protocol: no
// external actor reconstructs its PID/group to signal it after its parent exits.
func TestCLIExecNativeChild(t *testing.T) {
	arguments := os.Args[1:]
	at := -1
	for i, arg := range arguments {
		if arg == "--" {
			at = i + 1
			break
		}
	}
	if at < 0 || len(arguments) < at+3 {
		return
	}
	role, dir, mode := arguments[at], arguments[at+1], arguments[at+2]
	if role != "leader" && role != "background" {
		return
	}
	fail := func(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(41) }
	if role == "background" {
		if mode != "background" {
			_, _ = fmt.Fprint(os.Stderr, "native stderr prefix")
		}
		if err := cliNativeRecord(filepath.Join(dir, "background.json")); err != nil {
			fail(err)
		}
		// Finite fail-safe is not proof. The caller still waits for original birth
		// retirement after requesting cooperative stop or cancellation-group cleanup.
		_ = cliNativeAwait(filepath.Join(dir, "stop-background"), 30*time.Second)
		os.Exit(0)
	}
	if err := cliNativeRecord(filepath.Join(dir, "leader.json")); err != nil {
		fail(err)
	}
	if mode == "signal" {
		if err := cliNativeAwait(filepath.Join(dir, "release"), 10*time.Second); err != nil {
			fail(err)
		}
		_, _ = fmt.Fprint(os.Stderr, strings.Repeat("λ", 210))
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		time.Sleep(time.Second)
		os.Exit(42)
	}
	executable, err := os.Executable()
	if err != nil {
		fail(err)
	}
	background := exec.Command(executable, "-test.run=^TestCLIExecNativeChild$", "--", "background", dir, mode)
	// Nil stdio is null; only inherited modes keep the original stderr open.
	if mode != "background" {
		background.Stderr = os.Stderr
	}
	if err = background.Start(); err != nil {
		fail(err)
	}
	if err = cliNativeAwait(filepath.Join(dir, "background.json"), 10*time.Second); err != nil {
		fail(err)
	}
	if err = cliNativeAwait(filepath.Join(dir, "release"), 10*time.Second); err != nil {
		fail(err)
	}
	if mode == "cancel" {
		time.Sleep(30 * time.Second)
		os.Exit(43)
	}
	_, _ = fmt.Fprint(os.Stdout, "native-parent")
	if mode == "inherited-failure" {
		os.Exit(7)
	}
	os.Exit(0)
}

func TestCLIExecNativeBackgroundPipeAndCancellationPolicy(t *testing.T) {
	if os.Getenv("OTTO_ORCHESTRATOR_EXEC_NATIVE") != "1" {
		t.Skip("root-only actual CLI owner/background policy qualification")
	}
	for _, mode := range []string{"background", "inherited-success", "inherited-failure", "cancel", "signal"} {
		t.Run(mode, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "otto-native-cli-owner-")
			if err != nil {
				t.Fatal(err)
			}
			inspector, err := processidentity.NewInspector()
			if err != nil {
				_ = os.Remove(dir)
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			started := false
			t.Cleanup(func() {
				// Stop files are the still-running fixture's own authority, not a PID signal.
				if e := os.WriteFile(filepath.Join(dir, "stop-background"), []byte("stop"), 0600); e != nil {
					t.Error(e)
				}
				cancel()
				if started {
					reported := false
					for {
						select {
						case <-done:
							goto joined
						case <-time.After(10 * time.Second):
							if !reported {
								t.Errorf("retaining original CLI call/controller until join; preserving %s", dir)
								reported = true
							}
						}
					}
				}
			joined:
				var identity cliNativeIdentity
				var e error
				if started && mode != "signal" {
					reported := false
					for {
						identity, e = cliNativeRead(filepath.Join(dir, "background.json"))
						if e == nil {
							break
						}
						if !reported {
							t.Errorf("retaining original cooperative background controller until expected identity is proved; preserving %s: %v", dir, e)
							reported = true
						}
						// Missing, malformed or unreadable expected identity is not no-child proof.
						// Keep this original stop-file authority AND cleanup stack alive, not only
						// its pathname or an unrelated PID discovered from a process inventory.
						time.Sleep(100 * time.Millisecond)
					}
					reported = false
					for {
						current, probeErr := inspector.InspectBasic(context.Background(), processidentity.PID(identity.PID))
						if probeErr == nil && (current == nil || current.Birth != identity.Birth || current.Zombie) {
							break
						}
						if !reported {
							t.Logf("retaining cooperative fixture controller until original background retires: %s", dir)
							reported = true
						}
						time.Sleep(100 * time.Millisecond)
					}
				}
				if e = os.RemoveAll(dir); e != nil {
					t.Error(e)
				}
			})
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			var text string
			var callErr error
			started = true
			go func() {
				defer close(done)
				text, callErr = RunCLIExec(ctx, executable, []string{"-test.run=^TestCLIExecNativeChild$", "--", "leader", dir, mode}, "private literal prompt", dir, 10*time.Second)
			}()
			if err = cliNativeAwait(filepath.Join(dir, "leader.json"), 5*time.Second); err != nil {
				t.Fatal(err)
			}
			leader, err := cliNativeRead(filepath.Join(dir, "leader.json"))
			if err != nil {
				t.Fatal(err)
			}
			var background cliNativeIdentity
			if mode != "signal" {
				if err = cliNativeAwait(filepath.Join(dir, "background.json"), 5*time.Second); err != nil {
					t.Fatal(err)
				}
				background, err = cliNativeRead(filepath.Join(dir, "background.json"))
				if err != nil {
					t.Fatal(err)
				}
				if leader.Group != leader.PID || background.Group != leader.Group {
					t.Fatal("fixture did not inherit original private group", leader, background)
				}
				current, e := inspector.InspectBasic(context.Background(), processidentity.PID(background.PID))
				if e != nil || current == nil || current.Birth != background.Birth || current.Zombie {
					t.Fatal("original background was not live at admission", e)
				}
			}
			select {
			case <-done:
				t.Fatal("CLI completed before private leader release", callErr)
			default:
			}
			begin := time.Now()
			if mode == "cancel" {
				cancel()
			} else if err = os.WriteFile(filepath.Join(dir, "release"), []byte("release"), 0600); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("original CLI call did not settle")
			}
			elapsed := time.Since(begin)
			switch mode {
			case "background":
				if callErr != nil || text != "native-parent" {
					t.Fatal("normal background output changed", text, callErr)
				}
			case "inherited-success":
				if callErr == nil || callErr.Error() != fmt.Sprintf("upstream: failed to spawn '%s': %s", executable, exec.ErrWaitDelay) {
					t.Fatal("native inherited descriptor grace error changed", callErr)
				}
				if elapsed < time.Second {
					t.Fatal("native inherited descriptor closed before original1s grace", elapsed)
				}
			case "inherited-failure":
				if callErr == nil || callErr.Error() != fmt.Sprintf("upstream: '%s' exited with exit status: 7: native stderr prefix", executable) {
					t.Fatal("native nonzero status lost to pipe deadline", callErr)
				}
				if elapsed < time.Second {
					t.Fatal("nonzero native descriptor closed before1s grace", elapsed)
				}
			case "cancel":
				if !errors.Is(callErr, context.Canceled) || elapsed > 2*time.Second {
					t.Fatal("native cancellation was late or changed error", callErr, elapsed)
				}
			case "signal":
				if callErr == nil || callErr.Error() != fmt.Sprintf("upstream: '%s' exited with signal: 15 (SIGTERM): %s", executable, strings.Repeat("λ", 200)) {
					t.Fatal("actual signal/200rune metadata changed", callErr)
				}
			}
			if _, err = processidentity.ObserveChildUnreaped(processidentity.PID(leader.PID)); !errors.Is(err, syscall.ECHILD) {
				t.Fatal("CLI returned before original sole Wait", err)
			}
			if mode != "signal" {
				current, e := inspector.InspectBasic(context.Background(), processidentity.PID(background.PID))
				if e != nil {
					t.Fatal(e)
				}
				live := current != nil && current.Birth == background.Birth && !current.Zombie
				if mode == "cancel" {
					if live {
						t.Fatal("CLI cancellation returned with original group member still live")
					}
				} else {
					if !live {
						t.Fatal("normal completion killed successful background work")
					}
					cancel() // Completed-call cancellation must not retain a late signal source.
					time.Sleep(20 * time.Millisecond)
					current, e = inspector.InspectBasic(context.Background(), processidentity.PID(background.PID))
					if e != nil || current == nil || current.Birth != background.Birth || current.Zombie {
						t.Fatal("late cancel signaled completed background group", e)
					}
				}
			}
		})
	}
}
