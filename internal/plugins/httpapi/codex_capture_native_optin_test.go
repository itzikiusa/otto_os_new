//go:build darwin || linux

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"otto/internal/ownedcommand"
	"otto/internal/plugins/protocol"
	"otto/internal/processidentity"
)

type codexCaptureNativeIdentity struct {
	PID   int
	Group int
	Birth processidentity.Birth
}

func codexCaptureNativeRecord(path string) error {
	inspector, err := processidentity.NewInspector()
	if err != nil {
		return err
	}
	basic, err := inspector.InspectBasic(context.Background(), processidentity.PID(os.Getpid()))
	if err != nil {
		return err
	}
	if basic == nil {
		return errors.New("fixture self identity missing")
	}
	raw, err := json.Marshal(codexCaptureNativeIdentity{PID: os.Getpid(), Group: syscall.Getpgrp(), Birth: basic.Birth})
	if err != nil {
		return err
	}
	// Atomic readiness only after all identity/output observations are complete.
	temporary := path + ".pending"
	if err = os.WriteFile(temporary, raw, 0600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}
func codexCaptureNativeAwait(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return fmt.Errorf("private capture fixture readiness timeout: %s", filepath.Base(path))
}

// Root-only disposable test executable roles. The grandchild intentionally
// inherits its original parent's group/stderr, while the parent never reaps it.
// This is a controlled process contract fixture, never an installed Codex CLI.
func TestPluginCodexCaptureNativeChild(t *testing.T) {
	role := os.Getenv("OTTO_CODEX_CAPTURE_ROLE")
	if role == "" {
		return
	}
	dir := os.Getenv("OTTO_CODEX_CAPTURE_DIR")
	fail := func(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(42) }
	if role == "descendant" {
		// stdout must be null, while >64KiB stderr must continue draining after its
		// retained diagnostic prefix is full. Publish readiness after both writes.
		if _, err := fmt.Fprint(os.Stdout, strings.Repeat("discarded stdout\n", 65536)); err != nil {
			fail(err)
		}
		if _, err := fmt.Fprint(os.Stderr, strings.Repeat("é", 40000)); err != nil {
			fail(err)
		}
		if err := codexCaptureNativeRecord(filepath.Join(dir, "descendant.json")); err != nil {
			fail(err)
		}
		time.Sleep(30 * time.Second)
		os.Exit(43)
	}
	if role != "parent" {
		fail(errors.New("invalid private capture role"))
	}
	self, err := os.Executable()
	if err != nil {
		fail(err)
	}
	descendant := exec.Command(self, "-test.run=^TestPluginCodexCaptureNativeChild$", "--")
	descendant.Env = append(os.Environ(), "OTTO_CODEX_CAPTURE_ROLE=descendant")
	descendant.Stdout = os.Stdout
	descendant.Stderr = os.Stderr
	// Deliberately inherit group. Never set Setpgid/setsid or hand the test a
	// reconstructed PID signal capability; the real shared owner must retire it.
	if err = descendant.Start(); err != nil {
		fail(err)
	}
	if err = codexCaptureNativeAwait(filepath.Join(dir, "descendant.json"), 10*time.Second); err != nil {
		fail(err)
	}
	if err = codexCaptureNativeRecord(filepath.Join(dir, "parent.json")); err != nil {
		fail(err)
	}
	if err = codexCaptureNativeAwait(filepath.Join(dir, "release-parent"), 10*time.Second); err != nil {
		fail(err)
	}
	if os.Getenv("OTTO_CODEX_CAPTURE_MODE") == "cancel" {
		// The test cancels only after both identities and the inherited stderr drain
		// are observed. Parent and stderr-holding child must join before return.
		time.Sleep(30 * time.Second)
		os.Exit(44)
	}
	output := ""
	for i, arg := range os.Args {
		if arg == "--output-last-message" && i+1 < len(os.Args) {
			output = os.Args[i+1]
		}
	}
	if output == "" {
		fail(errors.New("fixture result path missing"))
	}
	if err = os.WriteFile(output, []byte("private capture result"), 0600); err != nil {
		fail(err)
	}
	// Natural leader exit with a still-live same-group stderr holder.
	os.Exit(0)
}

type codexCaptureObservedExecutor struct {
	actual   *ownedcommand.Executor
	returned atomic.Bool
	closed   atomic.Bool
	stderr   *prefixBuffer
}

func (e *codexCaptureObservedExecutor) Run(ctx context.Context, c ownedcommand.Command) (ownedcommand.Output, error) {
	if !c.IgnoreStdout || c.WaitDelay != time.Second {
		return ownedcommand.Output{}, errors.New("actual Codex capture options missing")
	}
	var ok bool
	e.stderr, ok = c.Stderr.(*prefixBuffer)
	if !ok {
		return ownedcommand.Output{}, errors.New("actual bounded Codex stderr writer missing")
	}
	out, err := e.actual.Run(ctx, c)
	e.returned.Store(true)
	return out, err
}
func (e *codexCaptureObservedExecutor) Close(ctx context.Context) error {
	err := e.actual.Close(ctx)
	if err == nil {
		e.closed.Store(true)
	}
	return err
}
func codexCaptureNativeRead(t *testing.T, path string) codexCaptureNativeIdentity {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var value codexCaptureNativeIdentity
	if err = json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	if value.PID <= 0 || value.Group <= 0 {
		t.Fatal("incomplete native fixture identity", value)
	}
	return value
}

func TestPluginCodexCaptureNativeDescendantsJoinBeforeScratchRemoval(t *testing.T) {
	if os.Getenv("OTTO_PLUGIN_TEST_CODEX_CAPTURE_OS") != "1" {
		t.Skip("root-only private new-capture descendant fixture")
	}
	for _, mode := range []string{"success", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "otto-native-codex-controller-")
			if err != nil {
				t.Fatal(err)
			}
			scratch, err := os.MkdirTemp("", "otto-native-codex-scratch-")
			if err != nil {
				_ = os.Remove(dir)
				t.Fatal(err)
			}
			var owned *HeadlessAgents
			type fixturePair struct{ parent, descendant codexCaptureNativeIdentity }
			var identities atomic.Pointer[fixturePair]
			inspector, err := processidentity.NewInspector()
			if err != nil {
				_ = os.Remove(dir)
				_ = os.Remove(scratch)
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(func() {
				cancel()
				if owned != nil {
					reported := false
					for {
						bounded, stop := context.WithTimeout(context.Background(), 10*time.Second)
						closeErr := owned.Close(bounded)
						stop()
						if owned.Codex.ShutdownComplete() {
							if closeErr != nil {
								t.Errorf("native owner joined with terminal cleanup residue; preserving %s and %s: %v", dir, scratch, closeErr)
								return
							}
							break
						}
						if !reported {
							t.Errorf("retaining original native fixture controller until proof; preserving %s and %s: %v", dir, scratch, closeErr)
							reported = true
						}
						// Retain this cleanup stack and the SAME runner/executor, not a background
						// goroutine that test-main exit could abandon. Root runs with -timeout=0.
						time.Sleep(100 * time.Millisecond)
					}
					pair := identities.Load()
					if pair == nil {
						t.Errorf("joined fixture lacks recorded original identities; preserving %s and %s", dir, scratch)
						return
					}
					for _, identity := range []codexCaptureNativeIdentity{pair.parent, pair.descendant} {
						basic, e := inspector.InspectBasic(context.Background(), processidentity.PID(identity.PID))
						if e != nil || basic != nil && basic.Birth == identity.Birth && !basic.Zombie {
							t.Errorf("original identity not proved retired; preserving %s and %s: %v", dir, scratch, e)
							return
						}
					}
				}
				// Only known-private roots, after original owner AND incarnation proof.
				// Scratch must already be empty; never recursively erase retained captures.
				if e := os.Remove(scratch); e != nil {
					t.Errorf("private scratch residue preserved at %s: %v", scratch, e)
					return
				}
				if e := os.RemoveAll(dir); e != nil {
					t.Errorf("private fixture residue at %s: %v", dir, e)
				}
			})
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
			wrapper := filepath.Join(dir, "private codex capture")
			if err = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec "+quote(self)+" -test.run='^TestPluginCodexCaptureNativeChild$' -- \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			environment := []string{"PATH=", "HOME=" + dir, "OTTO_CODEX_CAPTURE_ROLE=parent", "OTTO_CODEX_CAPTURE_DIR=" + dir, "OTTO_CODEX_CAPTURE_MODE=" + mode, "GORACE=atexit_sleep_ms=0"}
			var observed *codexCaptureObservedExecutor
			runner, err := withOwnedCodex(context.Background(), HeadlessAgents{CodexBinary: wrapper, Env: environment, TempDir: scratch}, func(ctx context.Context, o ownedcommand.ExecutorOptions) (codexExecutor, error) {
				actual, e := ownedcommand.NewExecutor(ctx, o)
				if e != nil {
					return nil, e
				}
				observed = &codexCaptureObservedExecutor{actual: actual}
				return observed, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			owned = &runner
			var unlinkChecks atomic.Int32
			runner.Codex.remove = func(path string) error {
				// The positive executor Close receipt includes the original group's repeated
				// quiescence observations, joined exit notifier, sole Wait and pipe copier.
				// Independently check that receipt BEFORE either result or scratch deletion.
				if observed == nil || !observed.returned.Load() || !observed.closed.Load() {
					return errors.New("scratch deletion preceded original executor/capture join")
				}
				if len(observed.stderr.data) != 64*1024 {
					return errors.New("actual stderr prefix was not bounded/drained")
				}
				pair := identities.Load()
				if pair == nil {
					return errors.New("original fixture identities were not admitted")
				}
				if _, e := processidentity.ObserveChildUnreaped(processidentity.PID(pair.parent.PID)); !errors.Is(e, syscall.ECHILD) {
					return fmt.Errorf("scratch deletion preceded original sole Wait: %v", e)
				}
				for _, identity := range []codexCaptureNativeIdentity{pair.parent, pair.descendant} {
					basic, e := inspector.InspectBasic(context.Background(), processidentity.PID(identity.PID))
					if e != nil {
						return e
					}
					if basic != nil && basic.Birth == identity.Birth && !basic.Zombie {
						return errors.New("scratch deletion preceded original process incarnation retirement")
					}
				}
				unlinkChecks.Add(1)
				return os.Remove(path)
			}
			type answer struct {
				text string
				err  error
			}
			result := make(chan answer, 1)
			provider := "codex"
			go func() {
				text, e := runner.Run(ctx, protocol.AgentRunRequest{Provider: &provider, Prompt: "private capture join"})
				result <- answer{text, e}
			}()
			if err = codexCaptureNativeAwait(filepath.Join(dir, "parent.json"), 5*time.Second); err != nil {
				t.Fatal(err)
			}
			parent := codexCaptureNativeRead(t, filepath.Join(dir, "parent.json"))
			descendant := codexCaptureNativeRead(t, filepath.Join(dir, "descendant.json"))
			if parent.Group != parent.PID || descendant.Group != parent.Group {
				t.Fatal("fixture did not inherit original owned group", parent, descendant)
			}
			for _, identity := range []codexCaptureNativeIdentity{parent, descendant} {
				basic, e := inspector.InspectBasic(context.Background(), processidentity.PID(identity.PID))
				if e != nil || basic == nil || basic.Birth != identity.Birth || basic.Zombie {
					t.Fatal("fixture incarnation was not live at readiness", identity, basic, e)
				}
			}
			select {
			case got := <-result:
				t.Fatal("Codex returned while original stderr holder was live", got)
			default:
			}
			identities.Store(&fixturePair{parent: parent, descendant: descendant})
			if err = os.WriteFile(filepath.Join(dir, "release-parent"), []byte("release"), 0600); err != nil {
				t.Fatal(err)
			}
			if mode == "cancel" {
				cancel()
			}
			select {
			case got := <-result:
				if mode == "success" {
					if got.err != nil || got.text != "private capture result" {
						t.Fatal("natural leader exit result lost", got)
					}
				} else if got.err == nil || !strings.Contains(got.err.Error(), "codex exec canceled") {
					t.Fatal("cancellation returned success", got)
				}
			case <-time.After(7 * time.Second):
				t.Fatal("new Codex capture owner did not settle")
			}
			if unlinkChecks.Load() != 2 {
				t.Fatal("result/scratch were not checked after original joins", unlinkChecks.Load())
			}
			files, e := os.ReadDir(scratch)
			if e != nil || len(files) != 0 {
				t.Fatal("proved result/captures retained", files, e)
			}
			if err = runner.Close(context.Background()); err != nil || !runner.Codex.ShutdownComplete() {
				t.Fatal("actual native owner did not close", err)
			}
		})
	}
}
