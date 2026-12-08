package engines

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func requireProcess(t *testing.T) {
	t.Helper()
	if os.Getenv("OTTO_ROOMS_TEST_RECAP_PROCESS") != "1" {
		t.Skip("root-only owned child process fixture")
	}
}
func TestRootOnlyRecapChildTimeoutFailureLiteralInput(t *testing.T) {
	requireProcess(t)
	dir := t.TempDir()
	if _, _, e := runCapture(context.Background(), "/bin/sleep", []string{"2"}, nil, dir, 10*time.Millisecond); e == nil {
		t.Fatal("timeout accepted")
	}
	if _, _, e := runCapture(context.Background(), "/usr/bin/false", nil, nil, dir, 2*time.Second); e == nil {
		t.Fatal("failure accepted")
	} else {
		var failure core.Error
		if !errors.As(e, &failure) || failure.Kind != core.Upstream || failure.Detail != "Local recognition/summary process failed (exit status: 1); check installation, model and Codex sign-in" {
			t.Fatal("source exit-status diagnostic mismatch", e)
		}
	}
	b, _, e := runCapture(context.Background(), "/bin/cat", nil, []byte("a literal $(command)"), dir, 2*time.Second)
	if e != nil || string(b) != "a literal $(command)" {
		t.Fatal("literal input changed", e)
	}
}
func TestRootOnlyRecapCancellationJoinsOwnedProcess(t *testing.T) {
	requireProcess(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "wait.sh")
	pidFile := filepath.Join(dir, "pid")
	if e := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s' \"$$\" > \"$1\"\nexec /bin/sleep 30\n"), 0700); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, e := runCapture(ctx, script, []string{pidFile}, nil, dir, time.Minute); done <- e }()
	deadline := time.Now().Add(3 * time.Second)
	var pid string
	for time.Now().Before(deadline) {
		b, e := os.ReadFile(pidFile)
		if e == nil && len(b) > 0 {
			pid = string(b)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == "" {
		t.Fatal("fixture failed to start")
	}
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled process not joined")
	}
	if processAlive(pid) {
		t.Fatal("owned child still alive")
	}
}
func TestRootOnlyRecapOutputLimitsAndEnvironment(t *testing.T) {
	requireProcess(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "test.sh")
	if e := os.WriteFile(script, []byte("#!/bin/sh\n/usr/bin/env\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("OTTO_RECAP_PRIVATE_TEST_SECRET", "must-never-inherit")
	b, _, e := runCapture(context.Background(), script, nil, nil, dir, 2*time.Second)
	if e != nil || strings.Contains(string(b), "must-never-inherit") {
		t.Fatal("environment isolation failed", e)
	}
	if e := os.WriteFile(script, []byte("#!/bin/sh\n/usr/bin/head -c 262145 /dev/zero\nexec /bin/sleep 30\n"), 0700); e != nil {
		t.Fatal(e)
	}
	if _, _, e := runCapture(context.Background(), script, nil, nil, dir, 2*time.Second); e == nil || !strings.Contains(e.Error(), "output exceeded its limit") {
		t.Fatal("overflow not refused", e)
	}
}

func processAlive(raw string) bool {
	pid, e := strconv.Atoi(raw)
	return e == nil && syscall.Kill(pid, 0) == nil
}
