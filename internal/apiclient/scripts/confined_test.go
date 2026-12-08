package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func confinedFixture(t *testing.T) (ConfinedOptions, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(root, `helper"quoted`)
	launcher := filepath.Join(root, "launcher")
	for _, path := range []string{helper, launcher} {
		if err := os.WriteFile(path, []byte("synthetic file; never executed"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return ConfinedOptions{Executable: helper, TemporaryDirectory: root}, launcher
}
func confinedJob(t *testing.T, parent string) string {
	t.Helper()
	path := filepath.Join(parent, `job"quoted\name`)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}
func TestConfinedPublicConstructorUsesFixedDarwinLauncher(t *testing.T) {
	options, _ := confinedFixture(t)
	runner, err := NewConfined(options)
	if runtime.GOOS != "darwin" {
		if err == nil {
			t.Fatal("unsupported OS accepted")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	command, err := runner.runner.commandFor(confinedJob(t, options.TemporaryDirectory))
	if err != nil {
		t.Fatal(err)
	}
	if command.Path != "/usr/bin/sandbox-exec" || command.Args[0] != "/usr/bin/sandbox-exec" || command.Args[1] != "-p" || command.Args[3] != options.Executable || command.Args[4] != "apiclient-script" || len(command.Args) != 5 {
		t.Fatalf("unreviewed launch: %#v", command.Args)
	}
	if command.Env == nil || len(command.Env) != 0 || len(command.ExtraFiles) != 0 {
		t.Fatalf("inherited environment/files: %#v %#v", command.Env, command.ExtraFiles)
	}
	if command.Dir == "" {
		t.Fatal("missing private CWD")
	}
}
func TestConfinedHostValidationFailsBeforeAdmission(t *testing.T) {
	for _, kind := range []string{"os", "launcher-missing", "helper-missing", "helper-relative", "helper-control", "launcher-mode", "helper-symlink", "temp-relative"} {
		t.Run(kind, func(t *testing.T) {
			options, launcher := confinedFixture(t)
			platform := "darwin"
			switch kind {
			case "os":
				platform = "linux"
			case "launcher-missing":
				launcher += "absent"
			case "helper-missing":
				options.Executable += "absent"
			case "helper-relative":
				options.Executable = "helper"
			case "helper-control":
				options.Executable += "\n"
			case "launcher-mode":
				if err := os.Chmod(launcher, 0600); err != nil {
					t.Fatal(err)
				}
			case "helper-symlink":
				link := options.Executable + "link"
				if err := os.Symlink(options.Executable, link); err != nil {
					t.Fatal(err)
				}
				options.Executable = link
			case "temp-relative":
				options.TemporaryDirectory = "relative"
			}
			before := len(processSlots)
			if r, err := newConfined(options, platform, launcher); err == nil {
				r.Close()
				t.Fatal("invalid host accepted")
			}
			if len(processSlots) != before {
				t.Fatal("construction admitted a job")
			}
		})
	}
}
func TestConfinedExactPolicyEscapingAndNoJobAuthority(t *testing.T) {
	options, launcher := confinedFixture(t)
	runner, err := newConfined(options, "darwin", launcher)
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	private := confinedJob(t, options.TemporaryDirectory)
	cmd, err := runner.runner.commandFor(private)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/confined-policy.sb")
	if err != nil {
		t.Fatal(err)
	}
	expected := strings.ReplaceAll(strings.ReplaceAll(string(raw), "HELPER", strconv.Quote(options.Executable)), "JOB", strconv.Quote(private))
	if cmd.Args[2] != expected {
		t.Fatalf("policy changed:\n%s", cmd.Args[2])
	}
	if !strings.Contains(cmd.Args[2], `helper\"quoted`) || !strings.Contains(cmd.Args[2], `job\"quoted\\name`) {
		t.Fatalf("SBPL not quoted: %s", cmd.Args[2])
	}
	for _, grant := range []string{"system.sb", "Frameworks", "process-fork", "mach-lookup", `(subpath "/Users")`, `(subpath "/Users/")`, "(allow network", "/bin/sh"} {
		if strings.Contains(cmd.Args[2], grant) {
			t.Fatalf("unexpected grant %s", grant)
		}
	}
	var job Job
	if err := json.Unmarshal([]byte(`{"kind":"pre","code":"","ctx":{},"launcher":"/bin/sh","executable":"/bin/sh","grants":"(allow default)","arguments":["-c","bad"]}`), &job); err != nil {
		t.Fatal(err)
	}
	again, err := runner.runner.commandFor(private)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cmd.Args, again.Args) || again.Path != launcher {
		t.Fatal("job selected launcher/policy")
	}
}
func TestConfinedNoFallbackAfterOwnedArtifactReplacement(t *testing.T) {
	for _, kind := range []string{"helper", "launcher"} {
		t.Run(kind, func(t *testing.T) {
			options, launcher := confinedFixture(t)
			r, err := newConfined(options, "darwin", launcher)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			private := confinedJob(t, options.TemporaryDirectory)
			path := launcher
			if kind == "helper" {
				path = options.Executable
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("replacement"), 0700); err != nil {
				t.Fatal(err)
			}
			if cmd, err := r.runner.commandFor(private); err == nil || cmd != nil {
				t.Fatal("artifact swap accepted or fallback command returned")
			}
		})
	}
}
func TestConfinedRejectsUnsafePrivateJob(t *testing.T) {
	for _, kind := range []string{"relative", "control", "public", "symlink", "helper-inside-job"} {
		t.Run(kind, func(t *testing.T) {
			options, launcher := confinedFixture(t)
			r, err := newConfined(options, "darwin", launcher)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			private := confinedJob(t, options.TemporaryDirectory)
			switch kind {
			case "relative":
				private = "relative"
			case "control":
				private += "\n"
			case "public":
				if err := os.Chmod(private, 0755); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				link := private + "link"
				if err := os.Symlink(private, link); err != nil {
					t.Fatal(err)
				}
				private = link
			case "helper-inside-job":
				private = options.TemporaryDirectory
			}
			if cmd, err := r.runner.commandFor(private); err == nil || cmd != nil {
				t.Fatal("unsafe private CWD accepted")
			}
		})
	}
}

// No child is started: a removed host launcher must fail even when all slots
// are occupied, rather than joining the queue and eventually timing out there.
func TestConfinedRemovedLauncherFailsBeforeQueuedAdmission(t *testing.T) {
	options, launcher := confinedFixture(t)
	r, err := newConfined(options, "darwin", launcher)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for i := 0; i < MaxConcurrent; i++ {
		processSlots <- struct{}{}
	}
	defer func() {
		for i := 0; i < MaxConcurrent; i++ {
			<-processSlots
		}
	}()
	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = r.Run(ctx, Job{Kind: "pre", Code: "never executed", Context: json.RawMessage(`{}`)})
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("missing confinement queued or accepted: %v", err)
	}
	if len(processSlots) != MaxConcurrent {
		t.Fatal("missing confinement changed admission")
	}
}

func TestConfinedExplicitScratchExecutableMapDeny(t *testing.T) {
	options, launcher := confinedFixture(t)
	r, err := newConfined(options, "darwin", launcher)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	private := confinedJob(t, options.TemporaryDirectory)
	command, err := r.runner.commandFor(private)
	if err != nil {
		t.Fatal(err)
	}
	rule := "(deny file-map-executable (subpath " + strconv.Quote(private) + "))\n"
	if strings.Count(command.Args[2], rule) != 1 {
		t.Fatalf("missing exact private executable-map deny: %s", command.Args[2])
	}
	if strings.Contains(command.Args[2], "(deny file-map-executable)\n") {
		t.Fatal("unexpected global executable-map deny")
	}
	if !strings.Contains(command.Args[2], "(allow file-map-executable ") || !strings.Contains(command.Args[2], "(allow file-read* ") {
		t.Fatal("helper/library reads and executable maps lost")
	}
}
