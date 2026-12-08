package ownedcommand

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Root-only private protocol fixtures. Workers compile these but never execute
// an actual process; no installed Cargo, provider CLI or Blender is involved.
func TestOwnedCommandRootPrivateFullOutputAndDescendantJoin(t *testing.T) {
	if os.Getenv("OTTO_TEST_OWNED_COMMAND_OS") != "1" {
		t.Skip("root-only private process control")
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "private command")
	script := "#!/bin/sh\ni=0\nwhile [ $i -lt 20000 ]; do printf 'complete output line\\n'; i=$((i+1)); done\nprintf 'verification stderr\\n' >&2\n/bin/sleep 30 &\nexit 7\n"
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	executor, err := NewExecutor(context.Background(), ExecutorOptions{Environment: []string{"PATH=", "HOME=" + dir}, TempDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	out, err := executor.Run(context.Background(), Command{Program: program, Dir: dir, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal("original child/group ownership did not join", err)
	}
	if out.ExitCode != 7 || string(out.Stdout) != strings.Repeat("complete output line\n", 20000) || string(out.Stderr) != "verification stderr\n" {
		t.Fatal("capture/status changed", out.ExitCode, len(out.Stdout), string(out.Stderr))
	}
	if err = executor.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, glob := range []string{"otto-command-stdout-*", "otto-command-stderr-*"} {
		paths, e := filepath.Glob(filepath.Join(dir, glob))
		if e != nil || len(paths) != 0 {
			t.Fatal("joined capture retained", paths, e)
		}
	}
}
func TestOwnedCommandRootPrivateCancellationJoinsBeforeReturn(t *testing.T) {
	if os.Getenv("OTTO_TEST_OWNED_COMMAND_OS") != "1" {
		t.Skip("root-only private process control")
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "private command")
	ready := filepath.Join(dir, "ready")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf ready > \"$READY\"\n/bin/sleep 30 &\nwait\n"), 0700); err != nil {
		t.Fatal(err)
	}
	executor, err := NewExecutor(context.Background(), ExecutorOptions{Environment: []string{"PATH=", "HOME=" + dir, "READY=" + ready}, TempDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := executor.Run(ctx, Command{Program: program, Dir: dir, Timeout: 10 * time.Second})
		done <- e
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, e := os.Stat(ready); e == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("private fixture readiness failed")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err = <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		var unproved OwnershipError
		if errors.As(err, &unproved) {
			t.Fatal("cancellation returned without owned group join", err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("original child cleanup failed to settle")
	}
	if err = executor.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
