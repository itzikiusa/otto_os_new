package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/pty"
)

const helperFixtureEnv = "OTTO_OTTOD_DISPATCH_TEST_PROCESS"

func TestOttodHelperProcess(t *testing.T) {
	if os.Getenv(helperFixtureEnv) != "1" {
		return
	}
	split := -1
	for i, arg := range os.Args {
		if arg == "--" {
			split = i
			break
		}
	}
	if split < 0 {
		os.Exit(97)
	}
	os.Args = append([]string{os.Args[0]}, os.Args[split+1:]...)
	main()
	os.Exit(98)
}

func invokeOttodHelper(t *testing.T, args []string, marker *string, profile, input string) (int, string, string) {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, exe, append([]string{"-test.run=^TestOttodHelperProcess$", "--"}, args...)...)
	env := []string{}
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		switch name {
		case helperFixtureEnv, pty.HolderEnv, "OTTO_DATA_DIR", "OTTO_LOG_DIR", "HOME":
			continue
		}
		env = append(env, item)
	}
	command.Env = append(env, helperFixtureEnv+"=1", "OTTO_DATA_DIR="+profile, "OTTO_LOG_DIR="+filepath.Join(t.TempDir(), "must-not-exist"), "HOME="+t.TempDir())
	if marker != nil {
		command.Env = append(command.Env, pty.HolderEnv+"="+*marker)
	}
	command.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	e = command.Run()
	if ctx.Err() != nil {
		t.Fatalf("explicit helper hung: %v", ctx.Err())
	}
	code := 0
	if e != nil {
		var exit *exec.ExitError
		if !errors.As(e, &exit) {
			t.Fatal(e)
		}
		code = exit.ExitCode()
	}
	return code, stdout.String(), stderr.String()
}

func TestExplicitHolderDispatchPrecedesConfigurationAndValidationMarker(t *testing.T) {
	profile := t.TempDir()
	markerPath := filepath.Join(profile, "OTTO_MIGRATION_VALIDATION_ONLY")
	if e := os.WriteFile(markerPath, []byte("synthetic inert profile"), 0600); e != nil {
		t.Fatal(e)
	}
	empty := ""
	for _, args := range [][]string{{"pty-holder"}, {"pty-holder", "--version", "ignored"}} {
		code, out, stderr := invokeOttodHelper(t, args, &empty, profile, "not JSON")
		if code != 1 || !strings.HasPrefix(out, pty.HolderErrorPrefix+"parse request:") || strings.Contains(stderr, "validation-only") {
			t.Fatalf("explicit helper must own stdin/stdout before daemon state: code%d out%q stderr%q", code, out, stderr)
		}
	}
	entries, e := os.ReadDir(profile)
	if e != nil {
		t.Fatal(e)
	}
	if len(entries) != 1 || entries[0].Name() != "OTTO_MIGRATION_VALIDATION_ONLY" {
		t.Fatal("helper touched daemon state", entries)
	}
}

func TestHolderMarkerAloneDoesNotChooseHelperMode(t *testing.T) {
	profile := t.TempDir()
	if e := os.WriteFile(filepath.Join(profile, "OTTO_MIGRATION_VALIDATION_ONLY"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	empty := ""
	code, out, stderr := invokeOttodHelper(t, nil, &empty, profile, "not JSON")
	if code != 1 || out != "" || !strings.Contains(stderr, "validation-only") {
		t.Fatalf("environment chose helper instead of explicit daemon path: code%d out%q stderr%q", code, out, stderr)
	}
	code, out, stderr = invokeOttodHelper(t, []string{"--version"}, &empty, profile, "not JSON")
	if code != 0 || !strings.Contains(out, "rewrite development") || stderr != "" {
		t.Fatalf("marker overrode explicit version: %d %q %q", code, out, stderr)
	}
}

func TestExplicitHolderRequiresItsInternalMarker(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "must-not-exist")
	code, out, stderr := invokeOttodHelper(t, []string{"pty-holder"}, nil, profile, "not JSON")
	if code != 2 || out != "" || !strings.Contains(stderr, "pty-holder: internal command") {
		t.Fatalf("holder gate not delegated to actual entry: %d %q %q", code, out, stderr)
	}
	if _, e := os.Stat(profile); !os.IsNotExist(e) {
		t.Fatal("holder opened daemon profile", e)
	}
}

func TestHolderExitCodeMatchesSourceClamp(t *testing.T) {
	for _, tc := range []struct{ code, want int }{{-1, 0}, {0, 0}, {1, 1}, {2, 2}, {255, 255}, {256, 255}} {
		if got := clampHelperExitCode(tc.code); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
