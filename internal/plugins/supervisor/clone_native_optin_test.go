//go:build darwin || linux

package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"otto/internal/plugins/protocol"
	"otto/internal/processidentity"
	"otto/internal/transcript"
)

type pluginCloneNativeIdentity struct {
	PID, Group                      int
	Birth                           processidentity.Birth
	Args                            []string
	Selected, Prompt, Pager, Config string
}

func pluginCloneNativeDiagnostic() []byte {
	return append([]byte(strings.Repeat("native clone stderr\n", 5000)), 0xff)
}
func pluginCloneNativeRecord(path string) error {
	inspector, err := processidentity.NewInspector()
	if err != nil {
		return err
	}
	basic, err := inspector.InspectBasic(context.Background(), processidentity.PID(os.Getpid()))
	if err != nil {
		return err
	}
	if basic == nil {
		return errors.New("private clone self identity unavailable")
	}
	args := os.Args[1:]
	for i, arg := range args {
		if arg == "--" {
			args = args[i+1:]
			break
		}
	}
	record := pluginCloneNativeIdentity{PID: os.Getpid(), Group: syscall.Getpgrp(), Birth: basic.Birth, Args: args, Selected: os.Getenv("SELECTED_CLONE_ENV"), Prompt: os.Getenv("GIT_TERMINAL_PROMPT"), Pager: os.Getenv("GIT_PAGER"), Config: os.Getenv("GIT_CONFIG_PARAMETERS")}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err = os.WriteFile(path+".pending", raw, 0600); err != nil {
		return err
	}
	return os.Rename(path+".pending", path)
}
func pluginCloneNativeAwait(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return fmt.Errorf("private clone fixture readiness timeout: %s", filepath.Base(path))
}
func pluginCloneNativeRead(t *testing.T, path string) pluginCloneNativeIdentity {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var identity pluginCloneNativeIdentity
	if err = json.Unmarshal(raw, &identity); err != nil {
		t.Fatal(err)
	}
	if identity.PID <= 0 || identity.Group <= 0 {
		t.Fatal("private clone identity incomplete", identity)
	}
	return identity
}

// Invoked only as a disposable private git executable, never actual git/network.
// Its child intentionally inherits original group and pipe descriptors, so only
// the production DEFAULT clone owner can retire it. No injected clone/executor.
func TestPluginCloneNativeChild(t *testing.T) {
	role := os.Getenv("OTTO_CLONE_NATIVE_ROLE")
	if role == "" {
		return
	}
	dir := os.Getenv("OTTO_CLONE_NATIVE_DIR")
	fail := func(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(41) }
	if role == "descendant" {
		if _, err := fmt.Fprint(os.Stdout, strings.Repeat("not clone diagnostic\n", 65536)); err != nil {
			fail(err)
		}
		if _, err := os.Stderr.Write(pluginCloneNativeDiagnostic()); err != nil {
			fail(err)
		}
		if err := pluginCloneNativeRecord(filepath.Join(dir, "descendant.json")); err != nil {
			fail(err)
		}
		time.Sleep(30 * time.Second)
		os.Exit(42)
	}
	if role != "parent" {
		fail(errors.New("private clone role invalid"))
	}
	self, err := os.Executable()
	if err != nil {
		fail(err)
	}
	descendant := exec.Command(self, "-test.run=^TestPluginCloneNativeChild$", "--")
	descendant.Env = append(os.Environ(), "OTTO_CLONE_NATIVE_ROLE=descendant")
	descendant.Stdout = os.Stdout
	descendant.Stderr = os.Stderr
	if err = descendant.Start(); err != nil {
		fail(err)
	}
	if err = pluginCloneNativeAwait(filepath.Join(dir, "descendant.json"), 10*time.Second); err != nil {
		fail(err)
	}
	if err = pluginCloneNativeRecord(filepath.Join(dir, "parent.json")); err != nil {
		fail(err)
	}
	if err = pluginCloneNativeAwait(filepath.Join(dir, "release"), 10*time.Second); err != nil {
		fail(err)
	}
	switch os.Getenv("OTTO_CLONE_NATIVE_MODE") {
	case "cancel":
		time.Sleep(30 * time.Second)
		os.Exit(43)
	case "failure":
		os.Exit(7)
	}
	destination := os.Args[len(os.Args)-1]
	if err = os.MkdirAll(destination, 0700); err != nil {
		fail(err)
	}
	if err = os.WriteFile(filepath.Join(destination, "otto-plugin.json"), []byte(`{"slug":"native-clone","name":"Native clone","exec":["never-enabled"]}`), 0600); err != nil {
		fail(err)
	}
	// Natural original-leader exit with its descendant still holding stderr.
	os.Exit(0)
}

func TestPluginCloneNativeDefaultOwnerCapturedEnvironmentAndDescendants(t *testing.T) {
	if os.Getenv("OTTO_PLUGIN_TEST_CLONE_OS") != "1" {
		t.Skip("root-only actual default-clone process qualification")
	}
	for _, mode := range []string{"success", "failure", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.MkdirTemp("", "otto-native-clone-controller-")
			if err != nil {
				t.Fatal(err)
			}
			type originalPair struct{ parent, descendant pluginCloneNativeIdentity }
			var pair atomic.Pointer[originalPair]
			var manager *Manager
			inspector, err := processidentity.NewInspector()
			if err != nil {
				_ = os.Remove(root)
				t.Fatal(err)
			}
			checkOriginal := func(identity pluginCloneNativeIdentity) error {
				basic, e := inspector.InspectBasic(context.Background(), processidentity.PID(identity.PID))
				if e != nil {
					return e
				}
				if basic != nil && basic.Birth == identity.Birth && !basic.Zombie {
					return errors.New("original clone process incarnation still live")
				}
				return nil
			}
			t.Cleanup(func() {
				if manager != nil {
					reported := false
					for {
						bounded, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						e := manager.CloseContext(bounded)
						cancel()
						if e == nil {
							break
						}
						if !reported {
							t.Errorf("retaining original clone controller until proof; preserving %s: %v", root, e)
							reported = true
						}
						// Keep the cleanup stack/original owner alive; never detach and let test
						// main exit while proof is unknown. Root uses -timeout=0 for this gate.
						time.Sleep(100 * time.Millisecond)
					}
					identities := pair.Load()
					if identities == nil {
						t.Errorf("joined clone lacks original identity records; preserving %s", root)
						return
					}
					for _, identity := range []pluginCloneNativeIdentity{identities.parent, identities.descendant} {
						if e := checkOriginal(identity); e != nil {
							t.Errorf("retired identity unproved; preserving %s: %v", root, e)
							return
						}
					}
				}
				if e := os.RemoveAll(root); e != nil {
					t.Errorf("private clone residue at %s: %v", root, e)
				}
			})
			bin := filepath.Join(root, "bin")
			if err = os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
			if err = os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec "+quote(self)+" -test.run='^TestPluginCloneNativeChild$' -- \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			selected := []string{"PATH=" + bin, "HOME=" + root, "SELECTED_CLONE_ENV=private-selected", "OTTO_CLONE_NATIVE_ROLE=parent", "OTTO_CLONE_NATIVE_DIR=" + root, "OTTO_CLONE_NATIVE_MODE=" + mode, "GORACE=atexit_sleep_ms=0"}
			registry := &fixtureRegistry{records: map[string]protocol.Record{}}
			manager, err = New(Config{PluginsHome: filepath.Join(root, "plugins"), DataDir: filepath.Join(root, "data"), HostAPI: "http://127.0.0.1:1/api/v1/plugin-host"}, registry, Dependencies{Environ: func() []string { return selected }, Stdout: io.Discard, Stderr: io.Discard})
			if err != nil {
				t.Fatal(err)
			}
			if manager.cloneExecutor != nil {
				t.Fatal("constructor created native clone executor")
			}
			// Changing caller input after construction must not select ambient/wrong git.
			selected[0] = "PATH=/no/such/clone-program"
			type answer struct {
				record protocol.Record
				err    error
			}
			result := make(chan answer, 1)
			source := "http://127.0.0.1:1/source.git"
			go func() { record, e := manager.Install(context.Background(), source); result <- answer{record, e} }()
			if err = pluginCloneNativeAwait(filepath.Join(root, "parent.json"), 5*time.Second); err != nil {
				t.Fatal(err)
			}
			parent := pluginCloneNativeRead(t, filepath.Join(root, "parent.json"))
			descendant := pluginCloneNativeRead(t, filepath.Join(root, "descendant.json"))
			if parent.Group != parent.PID || descendant.Group != parent.Group {
				t.Fatal("default clone lacks original private group", parent, descendant)
			}
			if parent.Selected != "private-selected" || parent.Prompt != "0" || parent.Pager != "cat" || parent.Config != "'core.fsmonitor=false' 'core.hooksPath=/dev/null'" {
				t.Fatal("default captured env/hardened git inputs lost", parent)
			}
			expectedArgs := []string{"-c", "protocol.allow=never", "-c", "protocol.http.allow=always", "-c", "protocol.https.allow=always", "clone", "--depth", "1", "--", source, filepath.Join(root, "plugins", "source")}
			if !reflect.DeepEqual(parent.Args, expectedArgs) {
				t.Fatal("source clone argv changed", parent.Args)
			}
			for _, identity := range []pluginCloneNativeIdentity{parent, descendant} {
				basic, e := inspector.InspectBasic(context.Background(), processidentity.PID(identity.PID))
				if e != nil || basic == nil || basic.Birth != identity.Birth || basic.Zombie {
					t.Fatal("original clone identity not live before retirement", identity, basic, e)
				}
			}
			pair.Store(&originalPair{parent: parent, descendant: descendant})
			select {
			case got := <-result:
				t.Fatal("default clone returned with live stderr holder", got.err)
			default:
			}
			if err = os.WriteFile(filepath.Join(root, "release"), []byte("release"), 0600); err != nil {
				t.Fatal(err)
			}
			if mode == "cancel" {
				// Uses DEFAULT Manager.Close cancellation, not request cancellation or an
				// injected Clone callback, while Install still holds the lifecycle lock.
				bounded, cancel := context.WithTimeout(context.Background(), 7*time.Second)
				err = manager.CloseContext(bounded)
				cancel()
				if err != nil {
					t.Fatal("default clone prevented Close join", err)
				}
			}
			select {
			case got := <-result:
				switch mode {
				case "success":
					if got.err != nil || got.record.Enabled || got.record.Source != filepath.Join(root, "plugins", "source") {
						t.Fatal("actual default clone installation failed", got.record.Source, got.err)
					}
				case "failure":
					if got.err == nil || got.err.Error() != "invalid: git clone failed: "+transcript.LossyUTF8(pluginCloneNativeDiagnostic()) {
						t.Fatal("actual complete stderr/UTF8 source diagnostic mismatch", got.err)
					}
				case "cancel":
					if !errors.Is(got.err, context.Canceled) {
						t.Fatal("manager shutdown did not cancel actual default clone", got.err)
					}
				}
			case <-time.After(7 * time.Second):
				t.Fatal("default clone did not settle after original group retirement")
			}
			if manager.cloneExecutor == nil {
				t.Fatal("actual default retained clone executor was bypassed")
			}
			if _, err = processidentity.ObserveChildUnreaped(processidentity.PID(parent.PID)); !errors.Is(err, syscall.ECHILD) {
				t.Fatal("default clone returned before sole Wait", err)
			}
			for _, identity := range []pluginCloneNativeIdentity{parent, descendant} {
				if err = checkOriginal(identity); err != nil {
					t.Fatal(err)
				}
			}
			for _, glob := range []string{"otto-command-stdout-*", "otto-command-stderr-*"} {
				paths, e := filepath.Glob(filepath.Join(root, "data", glob))
				if e != nil || len(paths) != 0 {
					t.Fatal("actual clone capture retained after proof", paths, e)
				}
			}
			if err = manager.CloseContext(context.Background()); err != nil {
				t.Fatal("default original clone owner did not close", err)
			}
		})
	}
}

func TestPluginCloneDirectorySourceCasesWithoutLaunch(t *testing.T) {
	for _, test := range []struct{ source, want string }{
		{"https://example.invalid/package.git.git///", "package"},
		{"https://example.invalid/.git.git", ""},
		{"https://example.invalid/package.git", "package"},
		{"https://example.invalid/package", "package"},
		{"https://example.invalid/package.GIT", "package.GIT"},
		{"https://example.invalid/package.git.other", "package.git.other"},
		{"https://example.invalid/../", ".."},
	} {
		if got := sourceCloneDirectoryName(test.source); got != test.want {
			t.Errorf("source component %q=%q want%q", test.source, got, test.want)
		}
	}
}
